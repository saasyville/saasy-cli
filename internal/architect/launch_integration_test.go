//go:build integration

package architect

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// handed is what the hand-over seam was given, in place of an exec.
type handed struct {
	dir, path string
	argv, env []string
}

// world is a machine with the project town as `project add` and `pin set`
// leave it: its charter, its workspace written from it, the session's folders
// there, one grant, a fake harness pinned at the tested version, and the
// home folder one of the test's own; the hand-over and tmux's answer held by
// the test, and no managed settings.
type world struct {
	t        *testing.T
	p        config.Paths
	cfg      *config.Config
	home     string
	grant    string
	record   string
	tmux     bool
	tmuxDead bool
	tmuxEnv  []string
	handedTo *handed
}

func newWorld(t *testing.T, text string) *world {
	t.Helper()
	w := &world{t: t, p: config.Paths{Root: testutil.TempHome(t)}, home: t.TempDir(), grant: t.TempDir()}
	t.Setenv("HOME", w.home)
	for _, name := range append(append([]string{}, providerSwitches...), baseURL, "CLAUDE_CONFIG_DIR", "TMUX") {
		t.Setenv(name, "")
	}
	// The temp folder's variables and the code-host tools' tokens, which a
	// start leaves out and names, unset whatever the test's own environment
	// holds.
	for _, name := range append(slices.Clone(tempDirs), run.ToolTokenNames...) {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{w.p.Studio("town"), w.p.Architect("town"), w.p.Records("town"), w.p.Pulls("town")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	harness, record := testutil.FakeHarness(t, "claude")
	w.record = record
	w.cfg = config.Default()
	w.cfg.Projects["town"] = config.Project{ArchitectGrants: []string{w.grant}}
	w.cfg.Pin = w.pinned(harness, pin.TestedClaude)
	w.save()
	testutil.Charter(t, w.p.Charter("town"), text)
	ch, err := charter.At(w.p, "town", w.cfg.Projects["town"]).Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ch.WriteWorkspace(t.Context()); err != nil {
		t.Fatal(err)
	}
	was, wasTmux, wasManaged := handOver, tmuxAsk, managedDir
	handOver = func(dir, path string, argv, env []string) error {
		w.handedTo = &handed{dir, path, argv, env}
		return nil
	}
	tmuxAsk = func(_ context.Context, _, _ string, env []string) (bool, bool) {
		w.tmuxEnv = env
		return w.tmux, w.tmux && w.tmuxDead
	}
	managedDir = t.TempDir()
	t.Cleanup(func() { handOver, tmuxAsk, managedDir = was, wasTmux, wasManaged })
	return w
}

// pinned is the pin of harness under version, copied into saasy's tools
// folder as `pin set` copies it; the other two tools are named alone.
func (w *world) pinned(harness, version string) *config.Pin {
	w.t.Helper()
	sum, err := pin.HashFile(harness)
	if err != nil {
		w.t.Fatal(err)
	}
	p, err := pin.Set(w.p, config.Pin{
		Claude:  config.PinnedTool{Version: version, Path: harness, SHA256: sum},
		Runtime: config.PinnedTool{Version: "0.0.78", Path: "/opt/srt/dist/cli.js", SHA256: strings.Repeat("a", 64)},
		Node:    config.PinnedTool{Version: "v25.9.0", Path: "/opt/node/bin/node", SHA256: strings.Repeat("b", 64)},
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return &p
}

func (w *world) save() {
	w.t.Helper()
	if err := config.Save(w.p, w.cfg); err != nil {
		w.t.Fatal(err)
	}
}

// start runs `saasy architect` with args, as from a terminal, and returns
// what it printed on standard error.
func (w *world) start(args ...string) (string, error) {
	w.t.Helper()
	w.handedTo = nil
	var stdout, stderr bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &stdout, Stderr: &stderr})
	root.SetArgs(append([]string{"architect"}, args...))
	root.SetContext(w.t.Context())
	err := root.Execute()
	if stdout.Len() > 0 {
		w.t.Errorf("saasy architect printed on standard output: %q", stdout.String())
	}
	return stderr.String(), err
}

func (w *world) real(path string) string {
	w.t.Helper()
	got, err := filepath.EvalSymlinks(path)
	if err != nil {
		w.t.Fatal(err)
	}
	return got
}

// rewrite writes the workspace again from the charter, as `charter sync`
// would: the floor names the studio, the architect folder, and each grant
// there by its real location, so a link at one or a grant gone changes the
// settings the start compares.
func (w *world) rewrite() {
	w.t.Helper()
	ch, err := charter.At(w.p, "town", w.cfg.Projects["town"]).Open(w.t.Context())
	if err == nil {
		_, err = ch.WriteWorkspace(w.t.Context())
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

// folders are the --add-dir flags of the session's folders on this world.
func (w *world) folders() []string {
	var flags []string
	for _, dir := range []string{w.p.Studio("town"), w.p.Architect("town"), w.p.Charter("town"), w.p.Records("town"), w.p.Pulls("town"), w.p.ConfigDir(), w.grant} {
		flags = append(flags, "--add-dir", w.real(dir))
	}
	return flags
}

// refusedWith wants the start refused saying each of says, with nothing
// handed over and, before the proof, the harness never started.
func (w *world) refusedWith(row string, proved bool, says ...string) {
	w.t.Helper()
	calls := len(testutil.HarnessCalls(w.t, w.record))
	_, err := w.start()
	if err == nil {
		w.t.Fatalf("%s: not refused", row)
	}
	for _, want := range says {
		if !strings.Contains(err.Error(), want) {
			w.t.Errorf("%s: the refusal does not say %q: %v", row, want, err)
		}
	}
	if w.handedTo != nil {
		w.t.Errorf("%s: refused, and handed over to %s", row, w.handedTo.path)
	}
	if started := len(testutil.HarnessCalls(w.t, w.record)) > calls; started != proved {
		w.t.Errorf("%s: the harness was started for the proof: %v", row, started)
	}
}

const town = "schema_version = 1\nticket_prefix = \"tw\"\n"

// `saasy architect` replaces itself with the pinned copy, in the workspace,
// with an --add-dir per session folder by its real location, the charter's
// model, effort, and mode, --remote-control named after the project when
// asked, no settings flag, and the environment passed through with
// DISABLE_UPDATES=1, printing nothing but warnings; with nothing in
// [architect], the mode auto and no model or effort. It refuses, in the order
// of the package's doc, a start from the session, a config at its old place,
// a charter that does not check, a workspace that is not its commit's, a
// local settings file that lifts the floor, one of saasy's own folders
// leading elsewhere, no pin, a pinned copy that changed, a harness pointed
// elsewhere, and settings the proof refuses, each with what mends it and
// nothing handed over, the harness started only for the proof. It warns of an
// untested pin, a folder that is not there, and a linked instructions file
// outside the folders, the one under CLAUDE_CONFIG_DIR where that is set.
// With architect_tmux it attaches the tmux session there is, saying the flags
// go unused, but not one whose pane is dead, which it refuses, saying how to
// start again; or makes one running itself with the same flags, word by word,
// keeping a pane that fails open, once the refusals pass out here; inside
// tmux it goes on as without.
func TestArchitectStartsTheSessionSaasyNeeds(t *testing.T) {
	w := newWorld(t, town+"[architect]\nmodel = \"claude-opus-5-5\"\neffort = \"high\"\nmode = \"plan\"\n")
	t.Setenv("SAASY_TEST_PASSED", "through")
	t.Setenv("DISABLE_UPDATES", "0")
	said, err := w.start("--remote-control")
	if err != nil || w.handedTo == nil {
		t.Fatalf("saasy architect: %v, %+v\n%s", err, w.handedTo, said)
	}
	copy := w.cfg.Pin.Claude.Path
	want := append(append([]string{copy}, w.folders()...), "--model", "claude-opus-5-5", "--effort", "high", "--permission-mode", "plan", "--remote-control", "town")
	if h := w.handedTo; h.dir != w.p.Workspace("town") || h.path != copy || !slices.Equal(h.argv, want) {
		t.Errorf("handed over in %s to %s with\n%q\nwant in %s to %s with\n%q", h.dir, h.path, h.argv, w.p.Workspace("town"), copy, want)
	}
	for _, arg := range w.handedTo.argv {
		if strings.HasPrefix(arg, "--setting") {
			t.Errorf("a settings flag is passed: %q", w.handedTo.argv)
		}
	}
	if env := w.handedTo.env; !slices.Contains(env, "SAASY_TEST_PASSED=through") || !slices.Contains(env, "DISABLE_UPDATES=1") || slices.Contains(env, "DISABLE_UPDATES=0") {
		t.Errorf("the environment handed over: %q", env)
	}
	if said != "" {
		t.Errorf("saasy architect printed before the hand-over: %q", said)
	}
	if calls := testutil.HarnessCalls(t, w.record); len(calls) != 3 || calls[0][2] != "--init-only" {
		t.Errorf("the harness was started for the proof as %q", calls)
	}

	// Left out, the mode is auto. The model and the effort are required, and
	// the fixture's charter is given them (testutil.Completed).
	bare := newWorld(t, town)
	if _, err := bare.start(); err != nil || !slices.Equal(bare.handedTo.argv, append(append([]string{bare.cfg.Pin.Claude.Path}, bare.folders()...), "--model", testutil.ArchitectModel, "--effort", testutil.ArchitectEffort, "--permission-mode", "auto")) {
		t.Errorf("a charter with no [architect]: %v, %+v", err, bare.handedTo)
	}

	// The warnings: an untested pin, a folder not there, a linked
	// instructions file outside the folders; a regular one is not warned of.
	harness, _ := testutil.FakeHarness(t, "claude")
	bare.cfg.Pin = bare.pinned(harness, "2.1.300")
	bare.save()
	if err := os.Remove(bare.grant); err != nil {
		t.Fatal(err)
	}
	bare.rewrite()
	if err := os.Mkdir(filepath.Join(bare.home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "CLAUDE.md")
	if err := os.WriteFile(elsewhere, []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	instructions := filepath.Join(bare.home, ".claude", "CLAUDE.md")
	if err := os.Symlink(elsewhere, instructions); err != nil {
		t.Fatal(err)
	}
	said, err = bare.start()
	for _, want := range []string{"warning: untested by saasy: the vendor CLI is pinned at version 2.1.300, and this saasy was tested with " + pin.TestedClaude, "warning: " + bare.grant + " is not there, and the session is not handed it", "warning: " + instructions + " leads to ", "Put a regular file there"} {
		if !strings.Contains(said, want) {
			t.Errorf("the warnings lack %q:\n%s", want, said)
		}
	}
	if err != nil || bare.handedTo == nil || slices.Contains(bare.handedTo.argv, bare.grant) {
		t.Errorf("a start with warnings: %v, %+v", err, bare.handedTo)
	}
	if err := os.Remove(instructions); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(instructions, []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if said, _ := bare.start(); strings.Contains(said, "CLAUDE.md") {
		t.Errorf("a regular instructions file is warned of:\n%s", said)
	}
	// Under CLAUDE_CONFIG_DIR, where the environment handed sets it, the
	// file there is the one judged.
	configDir := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(configDir, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", configDir)
	if said, _ := bare.start(); !strings.Contains(said, "warning: "+filepath.Join(configDir, "CLAUDE.md")+" leads to ") {
		t.Errorf("a linked instructions file under CLAUDE_CONFIG_DIR is not warned of:\n%s", said)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")

	// The refusals, in their order: every fault at once, each mended in turn.
	r := newWorld(t, town)
	// architect/, which the floor names only to close the agent folders in it
	// where it leads, so that the workspace is written again for its link: a
	// link at the records folder is the charter's check's refusal, by its
	// name.
	arch := r.p.Architect("town")
	if err := os.Remove(arch); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.p.Root, arch); err != nil {
		t.Fatal(err)
	}
	r.rewrite()
	good := r.cfg.Pin
	r.cfg.Pin = nil
	r.save()
	if err := os.Rename(r.p.Config(), r.p.OldConfig()); err != nil {
		t.Fatal(err)
	}
	testutil.CharterCommit(t, r.p.Charter("town"), map[string]string{charter.File: town + "[architect]\nmode = \"bypassPermissions\"\n"}, "a mode the floor closes")
	agents := filepath.Join(r.p.Workspace("town"), "AGENTS.md")
	written, err := os.ReadFile(agents)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agents, []byte("# edited by hand\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(r.p.Workspace("town"), ".claude", "settings.local.json")
	if err := os.WriteFile(local, []byte(`{"sandbox": {"enabled": false}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_USE_VERTEX", "1")
	testutil.HarnessFlag(t, r.record, "skip", "")
	t.Setenv(config.EnvSession, config.SessionArchitect)

	r.refusedWith("a start from the session", false, "inside the Architect's session", "a session already", "Nothing was started")
	t.Setenv(config.EnvSession, "")
	r.refusedWith("a config at its old place", false, "still at its old place", "`saasy serve` or `saasy charter sync` from a terminal", "Nothing was started")
	if err := os.Rename(r.p.OldConfig(), r.p.Config()); err != nil {
		t.Fatal(err)
	}
	r.refusedWith("a charter that does not check", false, `[architect] mode "bypassPermissions" is closed by the floor`)
	testutil.CharterCommit(t, r.p.Charter("town"), map[string]string{charter.File: town}, "the mode left out")
	r.refusedWith("a workspace that is not its commit's", false, agents, "not what the charter's commit gives", "`saasy charter sync --project town` writes them", "Nothing was started")
	if err := os.WriteFile(agents, written, 0o644); err != nil {
		t.Fatal(err)
	}
	r.refusedWith("a local settings file that lifts the floor", false, local, "sets sandbox.enabled, which the floor holds", "removing each from it mends it", "Nothing was started")
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	r.refusedWith("one of saasy's own folders leading elsewhere", false, arch+" leads to ", "the config root itself", "Put the folder itself there", "Nothing was started")
	if err := os.Remove(arch); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(arch, 0o755); err != nil {
		t.Fatal(err)
	}
	r.rewrite()
	r.refusedWith("no pin", false, "no pinned harness", "`saasy pin set`", "Nothing was started")
	r.cfg.Pin = good
	r.save()
	copied, err := os.ReadFile(good.Claude.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(good.Claude.Path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.refusedWith("a pinned copy that changed", false, "is not what was pinned as version "+pin.TestedClaude, "`saasy pin set`", "Nothing was started")
	if err := os.WriteFile(good.Claude.Path, copied, 0o755); err != nil {
		t.Fatal(err)
	}
	r.refusedWith("a harness pointed elsewhere", false, "CLAUDE_CODE_USE_VERTEX is set by the environment", "Nothing was started")
	t.Setenv("CLAUDE_CODE_USE_VERTEX", "")
	r.refusedWith("settings the proof refuses", true, "failed the proof that it loads the workspace's settings whole", "whose marker never appeared", "Nothing was started")
	if err := os.Remove(filepath.Join(r.record, "skip")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.start(); err != nil || r.handedTo == nil {
		t.Fatalf("every fault mended: %v", err)
	}

	// tmux, on the machine's word, with a tmux on the PATH.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	x := newWorld(t, town)
	x.cfg.ArchitectTmux = true
	x.save()
	x.tmux = true
	calls := len(testutil.HarnessCalls(t, x.record))
	said, err = x.start("--remote-control", "--resume", "abc")
	if err != nil || x.handedTo == nil || x.handedTo.path != filepath.Join(bin, "tmux") || !slices.Equal(x.handedTo.argv, []string{"tmux", "attach-session", "-t", "=town-architect"}) {
		t.Fatalf("attaching the tmux session there is: %v, %+v", err, x.handedTo)
	}
	if !strings.Contains(said, "warning: the tmux session town-architect is there already, and is attached as it is: --remote-control, --resume abc unused") || len(testutil.HarnessCalls(t, x.record)) != calls {
		t.Errorf("attaching says %q, and the harness was started %d times", said, len(testutil.HarnessCalls(t, x.record))-calls)
	}
	// A session whose pane is dead, a start there that ended and was kept by
	// remain-on-exit, is not attached.
	x.tmuxDead = true
	x.refusedWith("a tmux session whose pane is dead", false, "the tmux session town-architect holds a start that ended", "is not attached", "`tmux kill-session -t =town-architect`, then `saasy architect --project town`, starts again", "Nothing was started")
	x.tmux, x.tmuxDead = false, false
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The words one by one after new-session's options, with no shell between
	// and no -c, since the start inside changes into the workspace itself,
	// then the option that keeps a pane whose command fails open, in the same
	// call; a word that ends in a semicolon escaped.
	keep := []string{";", "set-option", "-w", "remain-on-exit", "failed"}
	inner := append([]string{"tmux", "new-session", "-s", "town-architect", x.real(self), "architect", "--root", x.p.Root, "--project", "town", "--remote-control", "--resume=abc"}, keep...)
	if _, err := x.start("--remote-control", "--resume", "abc"); err != nil || x.handedTo == nil || !slices.Equal(x.handedTo.argv, inner) {
		t.Fatalf("making the tmux session: %v, %+v; want %q", err, x.handedTo, inner)
	}
	if len(testutil.HarnessCalls(t, x.record)) == calls {
		t.Error("the tmux session was made before the proof")
	}
	if _, err := x.start("--resume", "abc;"); err != nil || x.handedTo == nil || !slices.Equal(x.handedTo.argv[len(x.handedTo.argv)-len(keep)-1:], append([]string{`--resume=abc\;`}, keep...)) {
		t.Errorf("a session ending in a semicolon: %v, %+v", err, x.handedTo)
	}
	testutil.HarnessFlag(t, x.record, "skip", "")
	x.refusedWith("a tmux session for a start the proof refuses", true, "failed the proof that it loads the workspace's settings whole")
	if err := os.Remove(filepath.Join(x.record, "skip")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX", "/tmp/tmux-501/default,1,0")
	if _, err := x.start(); err != nil || x.handedTo == nil || x.handedTo.path != x.cfg.Pin.Claude.Path {
		t.Errorf("inside tmux: %v, %+v", err, x.handedTo)
	}
	t.Setenv("TMUX", "")
	t.Setenv("PATH", t.TempDir())
	x.refusedWith("architect_tmux with no tmux on the PATH", false, "tmux is not on the PATH", "architect_tmux = false")
}

// saasy's own run secrets reach neither the harness nor tmux, in any of
// tmux's calls, each named in one warning and no value printed, with
// DISABLE_UPDATES=1 still there and tmux handed the terminal's environment,
// never an empty one; one given empty or twice is left out and named once;
// and the harness is handed SAASY_HOME, the absolute config root the command
// ran with, a --root with no SAASY_HOME among them, a relative one too.
func TestArchitectHandsOverNoSecretAndItsRoot(t *testing.T) {
	w := newWorld(t, town)
	// Set before each start: a start takes them out of its own environment.
	set := func() {
		for _, name := range run.EnvNames {
			t.Setenv(name, "value-of-"+name)
		}
	}
	set()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	check := func(row string, env []string, said string) {
		t.Helper()
		for _, kv := range env {
			if name, _, _ := strings.Cut(kv, "="); slices.Contains(run.EnvNames, name) {
				t.Errorf("%s: %s is handed over", row, name)
			}
		}
		lines := strings.Split(said, "\n")
		left := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "left out of the environment handed over") })
		if left < 0 || strings.Count(said, "left out of the environment") != 1 || strings.Contains(said, "value-of-") {
			t.Errorf("%s: the warning:\n%s", row, said)
			return
		}
		for _, name := range run.EnvNames {
			if !strings.Contains(lines[left], name) {
				t.Errorf("%s: the warning does not name %s: %s", row, name, lines[left])
			}
		}
	}
	for _, c := range []struct {
		row         string
		tmux, there bool
	}{{"the harness", false, false}, {"tmux attaching", true, true}, {"tmux making the session", true, false}} {
		w.cfg.ArchitectTmux, w.tmux, w.tmuxEnv = c.tmux, c.there, nil
		w.save()
		set()
		said, err := w.start()
		if err != nil || w.handedTo == nil {
			t.Fatalf("%s: %v\n%s", c.row, err, said)
		}
		check(c.row, w.handedTo.env, said)
		if c.tmux {
			check(c.row+", asked whether it has the session", w.tmuxEnv, said)
			// The terminal's own, there and not empty: an empty one would hand
			// a command tmux runs saasy's own environment (exec.Cmd's nil).
			for _, env := range [][]string{w.tmuxEnv, w.handedTo.env} {
				if len(env) == 0 || !slices.Contains(env, "HOME="+w.home) {
					t.Errorf("%s: tmux was handed %q", c.row, env)
				}
			}
		} else if !slices.Contains(w.handedTo.env, "DISABLE_UPDATES=1") || strings.Contains(strings.Join(w.handedTo.argv, " "), "value-of-") {
			t.Errorf("%s: handed %q with %q", c.row, w.handedTo.argv, w.handedTo.env)
		}
	}

	w.cfg.ArchitectTmux = false
	w.save()
	// One given empty is left out and named as well.
	set()
	t.Setenv(run.EnvNames[0], "")
	if said, err := w.start(); err != nil || w.handedTo == nil {
		t.Errorf("a secret given empty: %v\n%s", err, said)
	} else {
		check("a secret given empty", w.handedTo.env, said)
	}
	// One given twice is left out whole and named once, and DISABLE_UPDATES
	// and SAASY_HOME given twice are each handed once, as saasy sets them.
	secret := run.EnvNames[1]
	env, dropped := withoutSecrets([]string{secret + "=a", "PATH=/bin", secret + "=b", "DISABLE_UPDATES=0", config.EnvHome + "=/x", "DISABLE_UPDATES=", config.EnvHome + "=/y"}, run.EnvNames)
	if want := []string{"PATH=/bin", "DISABLE_UPDATES=1", config.EnvHome + "=/root"}; !slices.Equal(dropped, []string{secret}) || !slices.Equal(passed(env, "/root"), want) {
		t.Errorf("given twice: %q left out, %q handed; want %q", dropped, passed(env, "/root"), want)
	}

	t.Setenv(config.EnvHome, "")
	if err := os.Unsetenv(config.EnvHome); err != nil {
		t.Fatal(err)
	}
	config.RootOverride = w.p.Root
	t.Cleanup(func() { config.RootOverride = "" })
	if _, err := w.start(); err != nil || w.handedTo == nil || !filepath.IsAbs(w.p.Root) || !slices.Contains(w.handedTo.env, config.EnvHome+"="+w.p.Root) {
		t.Errorf("started with --root and no %s: %v, %+v", config.EnvHome, err, w.handedTo)
	}
	// A relative --root is handed as the absolute root it names.
	t.Chdir(filepath.Dir(w.p.Root))
	config.RootOverride = filepath.Base(w.p.Root)
	if _, err := w.start(); err != nil || w.handedTo == nil || !slices.Contains(w.handedTo.env, config.EnvHome+"="+w.p.Root) {
		t.Errorf("started with a relative --root: %v, %+v", err, w.handedTo)
	}
}

// Each code-host tool's token variable, set and set empty, a row each, reaches
// neither the harness nor tmux, in either of tmux's calls, nor saasy's own
// environment once the start has begun, so no program started before them
// holds it; each is named once in the one warning, beside saasy's own, with
// no value. A start that hands over to the harness, or makes the tmux session,
// says the session holds none of them; one that attaches the tmux session
// there is says it left them out of what it hands tmux, and that the session
// keeps the environment it was started with. A variable that is none of them
// passes, a name that holds one of theirs among them; given twice, one is
// left out whole and named once. That no read of saasy's secrets leaves one
// out is run's TestACodeHostToolsTokenIsNoSecretSaasyReads.
func TestArchitectHandsOverNoCodeHostToolsToken(t *testing.T) {
	// Each name as its tool documents it: gh's three beyond GH_TOKEN, hub's
	// two, glab's two beyond GITLAB_TOKEN, and lab's two, GITHUB_TOKEN once.
	goal := []string{"GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GITHUB_PASSWORD", "GITLAB_ACCESS_TOKEN", "OAUTH_TOKEN", "LAB_CORE_TOKEN", "CI_JOB_TOKEN"}
	if !slices.Equal(run.ToolTokenNames, goal) {
		t.Errorf("the code-host tools' token variables left out are %q, want %q", run.ToolTokenNames, goal)
	}
	w := newWorld(t, town)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	passes := []string{"SAASY_TEST_PASSED", "GITHUB_TOKEN_FILE", "MY_GITHUB_TOKEN", "OAUTH_TOKENS"}
	for _, name := range passes {
		t.Setenv(name, "through")
	}
	const (
		made     = " left out of the environment handed over, so the Architect's session holds no variable of these names: "
		attached = " left out of the environment handed over to tmux: "
		kept     = "warning: the tmux session town-architect is attached as it is, and keeps the environment it was started with: a session started holding a variable named above holds it still, until it is ended (`tmux kill-session -t =town-architect`) and started again (`saasy architect --project town`)"
	)
	// check wants env to hold none of goal and every name of passes, and the
	// one warning, in the words of a session made or of one attached, to name
	// each of want once, nothing else of goal, and nothing of passes, the
	// attached one followed by what an attached session keeps.
	check := func(row string, env []string, said string, want []string, attach bool) {
		t.Helper()
		for _, kv := range env {
			if name, _, _ := strings.Cut(kv, "="); slices.Contains(goal, name) {
				t.Errorf("%s: %s is handed over", row, name)
			}
		}
		for _, name := range passes {
			if !slices.Contains(env, name+"=through") {
				t.Errorf("%s: %s is not handed over", row, name)
			}
		}
		words, notes := made, 0
		if attach {
			words, notes = attached, 1
		}
		if strings.Count(said, "left out of the environment handed over") != 1 || strings.Count(said, words) != 1 || strings.Count(said, kept) != notes || strings.Contains(said, "value-of-") {
			t.Errorf("%s: the warning:\n%s", row, said)
			return
		}
		var warned []string
		for _, line := range strings.Split(said, "\n") {
			if list, _, ok := strings.Cut(line, words); ok {
				warned = strings.Split(strings.TrimPrefix(list, "warning: "), ", ")
			}
		}
		for _, name := range append(slices.Clone(goal), passes...) {
			named, times := 0, 0
			if slices.Contains(want, name) {
				times = 1
			}
			for _, got := range warned {
				if got == name {
					named++
				}
			}
			if named != times {
				t.Errorf("%s: the warning names %s %d times: %q", row, name, named, warned)
			}
		}
	}
	for _, c := range []struct {
		row         string
		tmux, there bool
	}{{"the harness", false, false}, {"tmux attaching", true, true}, {"tmux making the session", true, false}} {
		w.cfg.ArchitectTmux = c.tmux
		w.save()
		for _, name := range goal {
			for _, value := range []string{"value-of-" + name, ""} {
				row := c.row + ", " + name + "=" + value
				w.tmux, w.tmuxEnv = c.there, nil
				t.Setenv(name, value)
				said, err := w.start()
				if err != nil || w.handedTo == nil {
					t.Fatalf("%s: %v\n%s", row, err, said)
				}
				check(row, w.handedTo.env, said, []string{name}, c.there)
				if c.tmux {
					check(row+", asked whether it has the session", w.tmuxEnv, said, []string{name}, c.there)
				}
				if _, set := os.LookupEnv(name); set {
					t.Errorf("%s: saasy's own environment still holds %s", row, name)
				}
			}
		}
	}

	// Every one at once, beside saasy's own: one warning names them all.
	w.cfg.ArchitectTmux = false
	w.save()
	all := append(slices.Clone(run.EnvNames), goal...)
	for _, name := range all {
		t.Setenv(name, "value-of-"+name)
	}
	said, err := w.start()
	if err != nil || w.handedTo == nil {
		t.Fatalf("every one at once: %v\n%s", err, said)
	}
	check("every one at once", w.handedTo.env, said, goal, false)
	for _, name := range run.EnvNames {
		if !strings.Contains(said, name) {
			t.Errorf("every one at once: the warning does not name %s:\n%s", name, said)
		}
	}

	env, dropped := withoutNames([]string{"GITHUB_TOKEN=a", "PATH=/bin", "OAUTH_TOKEN=", "GITHUB_TOKEN=b", "GITHUB_TOKEN_FILE=/f", "MY_GITHUB_TOKEN=c"}, goal)
	if !slices.Equal(env, []string{"PATH=/bin", "GITHUB_TOKEN_FILE=/f", "MY_GITHUB_TOKEN=c"}) || !slices.Equal(dropped, []string{"GITHUB_TOKEN", "OAUTH_TOKEN"}) {
		t.Errorf("given twice: %q handed, %q left out", env, dropped)
	}
}

// The harness's local settings file in the workspace is refused while it sets
// a key the floor holds to a value the floor does not allow, or lists an
// excluded command (each key judged by the floor's own rule, not against the
// shared file), naming the key and the file and that removing it mends it,
// before the harness is started, and while it is not one JSON object; one
// that holds only rules, a held key at the floor's own value, an empty
// excluded list, or a starting mode, starts. Each of saasy's own folders is
// held by where it leads: a link at architect/ to the root, to projects/, to
// the project's own folder, to another project's, or to runs/, a link at the
// studio to a folder outside the root that holds it, and a file at the
// records folder's name are each refused, naming it, with the harness never
// started; plain folders start, and a grant not there is said with its path
// written out.
func TestArchitectRefusesWhatLiftsTheFloorBesideTheWorkspace(t *testing.T) {
	w := newWorld(t, town)
	local := filepath.Join(w.p.Workspace("town"), ".claude", "settings.local.json")
	for row, c := range map[string]struct {
		text string
		says []string
	}{
		"sandbox.enabled false":               {`{"sandbox": {"enabled": false}}`, []string{"sets sandbox.enabled, which the floor holds", "removing each from it mends it"}},
		"autoAllowBashIfSandboxed true":       {`{"sandbox": {"autoAllowBashIfSandboxed": true}}`, []string{"sets sandbox.autoAllowBashIfSandboxed, which", "removing each"}},
		"allowUnsandboxedCommands true, two":  {`{"sandbox": {"allowUnsandboxedCommands": true}, "permissions": {"disableBypassPermissionsMode": "allow"}}`, []string{"sets sandbox.allowUnsandboxedCommands, permissions.disableBypassPermissionsMode, which", "removing each"}},
		"a sandbox that is no object":         {`{"sandbox": true}`, []string{"sets sandbox, which", "removing each"}},
		"a file that is not JSON":             {`{"sandbox": `, []string{"cannot be judged: it is not one JSON object", "Remove it"}},
		"allow rules alone":                   {`{"permissions": {"allow": ["Bash(npm test *)"], "deny": []}}`, nil},
		"held keys at the floor's own values": {`{"sandbox": {"enabled": true, "autoAllowBashIfSandboxed": false}, "permissions": {"disableBypassPermissionsMode": "disable"}}`, nil},
		// The excluded commands, which merge, and each key by the floor's own
		// rule, not the rendered file.
		"an excluded command":                    {`{"sandbox": {"excludedCommands": ["go *"]}}`, []string{"sets sandbox.excludedCommands, which the floor holds", "runs outside the sandbox", "removing each"}},
		"no excluded command":                    {`{"sandbox": {"excludedCommands": []}}`, nil},
		"a starting mode":                        {`{"permissions": {"defaultMode": "plan"}}`, nil},
		"filesystem isolation left on":           {`{"sandbox": {"filesystem": {"disabled": false}}}`, nil},
		"bypass mode opened, with an allow rule": {`{"permissions": {"allow": ["Bash(go *)"], "disableBypassPermissionsMode": false}}`, []string{"sets permissions.disableBypassPermissionsMode, which"}},
	} {
		if err := os.WriteFile(local, []byte(c.text), 0o644); err != nil {
			t.Fatal(err)
		}
		if c.says == nil {
			if _, err := w.start(); err != nil || w.handedTo == nil {
				t.Errorf("%s: %v", row, err)
			}
			continue
		}
		w.refusedWith(row, false, append(c.says, local, "Nothing was started")...)
	}
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}

	link := func(name, target string) {
		t.Helper()
		if err := os.RemoveAll(name); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	plain := func(name string) {
		t.Helper()
		if err := os.RemoveAll(name); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(name, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	arch, studio, records := w.p.Architect("town"), w.p.Studio("town"), w.p.Records("town")
	for _, dir := range []string{w.p.Project("other"), w.p.Runs()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for row, c := range map[string]struct{ target, says string }{
		"the root":             {w.p.Root, "the config root itself"},
		"projects/":            {w.p.Projects(), "under the config root and not its own place"},
		"the project's folder": {w.p.Project("town"), "under the config root and not its own place"},
		"another project's":    {w.p.Project("other"), "under the config root and not its own place"},
		"runs/":                {w.p.Runs(), "under the config root and not its own place"},
	} {
		// The floor names the architect folder by its real location, and the
		// studio's git folder, so the workspace is written again for each
		// link, as `charter sync` would.
		link(arch, c.target)
		w.rewrite()
		w.refusedWith("architect/ as a link to "+row, false, arch+" leads to ", c.says, "Nothing was started")
	}
	plain(arch)
	w.rewrite()
	link(studio, filepath.Dir(w.p.Root))
	w.rewrite()
	w.refusedWith("the studio as a link to a folder that holds the root", false, studio+" leads to ", "which holds the config root")
	plain(studio)
	w.rewrite()
	if err := os.Remove(records); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(records, []byte("not a folder\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.refusedWith("a file at the records folder's name", false, records+" is not a folder")
	plain(records)

	gone := filepath.Join(t.TempDir(), "gone\x1b[2J\nthere")
	w.cfg.Projects["town"] = config.Project{ArchitectGrants: []string{gone}}
	w.save()
	w.rewrite()
	said, err := w.start()
	if err != nil || w.handedTo == nil || strings.ContainsAny(said, "\x1b") || !strings.Contains(said, "warning: "+cli.WrittenOut(gone)+" is not there") {
		t.Errorf("plain folders and a grant not there: %v\n%q", err, said)
	}
}

// --resume, with a session, with --resume=<session>, or with none for the
// harness to ask, and --continue go through the launcher, since the harness
// restores neither the folders nor the mode: each start carries the --add-dir
// flags and the charter's mode, then the flag as given. A session that opens
// with a dash, and --resume beside --continue, are refused with nothing
// handed over.
func TestAResumeGoesThroughTheLauncher(t *testing.T) {
	w := newWorld(t, town+"[architect]\nmode = \"acceptEdits\"\n")
	// The model and the effort the fixture's charter is given
	// (testutil.Completed).
	head := append(append([]string{w.cfg.Pin.Claude.Path}, w.folders()...), "--model", testutil.ArchitectModel, "--effort", testutil.ArchitectEffort, "--permission-mode", "acceptEdits")
	for args, tail := range map[string][]string{
		"--resume 4f2c":   {"--resume", "4f2c"},
		"--resume=4f2c":   {"--resume", "4f2c"},
		"--resume":        {"--resume"},
		"--continue":      {"--continue"},
		"--resume my one": nil,
	} {
		_, err := w.start(strings.Fields(args)...)
		if tail == nil {
			if err == nil || w.handedTo != nil {
				t.Errorf("%s: not refused: %+v", args, w.handedTo)
			}
			continue
		}
		if err != nil || w.handedTo == nil || !slices.Equal(w.handedTo.argv, append(append([]string{}, head...), tail...)) {
			t.Errorf("%s: %v, %+v; want %q", args, err, w.handedTo, append(append([]string{}, head...), tail...))
		}
	}
	for _, args := range [][]string{{"--resume=-x"}, {"--resume", "--continue"}, {"--resume", "4f2c", "--continue"}} {
		if _, err := w.start(args...); err == nil || w.handedTo != nil {
			t.Errorf("%q: not refused: %+v", args, w.handedTo)
		}
	}
}

// A subagent saasy installed in the workspace that is not what it recorded
// writing, edited, removed, or made a link, refuses the start as a workspace
// file that differs does, naming it, with `saasy charter sync` its mend and
// the harness never started; an edit in the studio's subagents folder that
// no sync has installed starts the session.
func TestArchitectRefusesASubagentThatDiffers(t *testing.T) {
	w := newWorld(t, town)
	studio := w.p.StudioSubagents("town")
	if err := os.MkdirAll(studio, 0o755); err != nil {
		t.Fatal(err)
	}
	definition := func(body string) []byte {
		return []byte("---\nname: reader\ndescription: Reads what a brief names\ntools: [Read]\n---\n" + body)
	}
	if err := os.WriteFile(filepath.Join(studio, "reader.md"), definition("Read.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.rewrite()
	installed := filepath.Join(w.p.WorkspaceAgents("town"), "reader.md")
	written, err := os.ReadFile(installed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.start(); err != nil || w.handedTo == nil {
		t.Fatalf("a start with the subagent installed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(studio, "reader.md"), definition("Read, and more.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.start(); err != nil || w.handedTo == nil {
		t.Errorf("a start after an edit in the studio no sync installed: %v", err)
	}
	for _, c := range []struct {
		row   string
		spoil func()
	}{
		{"edited", func() {
			if err := os.WriteFile(installed, append(append([]byte{}, written...), "Do more.\n"...), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"removed", func() {
			if err := os.Remove(installed); err != nil {
				t.Fatal(err)
			}
		}},
		{"made a link", func() {
			copied := filepath.Join(t.TempDir(), "reader.md")
			if err := os.Rename(installed, copied); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(copied, installed); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		if err := os.RemoveAll(installed); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(installed, written, 0o644); err != nil {
			t.Fatal(err)
		}
		c.spoil()
		w.refusedWith("an installed subagent "+c.row, false, installed, "not what the charter's commit gives", "`saasy charter sync --project town` writes them", "Nothing was started")
	}
}
