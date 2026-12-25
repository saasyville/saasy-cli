//go:build integration

package claudecode

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

const (
	realTicket = "ex-3f9a1c2"
	// Three words, each asked for by one source of instructions: the Builder's
	// instructions, the repo's own AGENTS.md, and a file only the vendor's
	// project settings source would load.
	instructionsCanary = "KESTREL-41"
	rulesCanary        = "OSPREY-12"
	projectCanary      = "PINEAPPLE-7"
)

// realFixture is a scratch repo on a ticket branch and a spec that runs
// the real claude CLI in it. These tests start real sessions and spend
// real tokens, so they run only with SAASY_RUNNER_TEST=1, with `claude` and
// `srt` installed, an installed `saasy` (make install) on the PATH for the
// hooks, and a login the session can reach from inside its sandbox: the
// subscription account's folder SAASY_RUNNER_LOGIN_DIR names, signed in by
// `saasy login claude`, or where none is named an Anthropic API key in
// ANTHROPIC_API_KEY; with neither they skip. Set SAASY_RUNNER_KEEP to a
// directory to keep each run's files, and SAASY_RUNNER_MODEL and
// SAASY_RUNNER_EFFORT to run each session on another model (realModel).
// With SAASY_RUNNER_LOGIN_DIR unset, read the key in a subshell so it
// stays out of the calling shell's environment.
//
//	( read -s ANTHROPIC_API_KEY && export ANTHROPIC_API_KEY && SAASY_RUNNER_TEST=1 SAASY_RUNNER_PINNED=1 make test-run RUN=TestRealRemovalAndRenameThroughTheBoundary PKG=./internal/runner/claudecode/ )
func realFixture(t *testing.T) (*Launcher, runner.RunSpec) {
	t.Helper()
	return realFixtureOn(t, os.Getenv("SAASY_RUNNER_LOGIN_DIR"))
}

// realModel is the model and effort a real test's session runs on:
// claude-sonnet-5-5 at medium, or the model SAASY_RUNNER_MODEL names at the
// effort SAASY_RUNNER_EFFORT names, the two set together, so that a model new
// to saasy's list is tried before a Builder runs on it. The model must be one
// of saasy's list for Claude Code by its exact ID, and the effort one it
// takes; anything else is refused before any session starts.
func realModel(getenv func(string) string) (model, effort string, err error) {
	model, effort = getenv("SAASY_RUNNER_MODEL"), getenv("SAASY_RUNNER_EFFORT")
	switch {
	case model == "" && effort == "":
		return "claude-sonnet-5-5", "medium", nil
	case model == "" || effort == "":
		return "", "", errors.New("SAASY_RUNNER_MODEL and SAASY_RUNNER_EFFORT are set together, or neither for claude-sonnet-5-5 at medium")
	}
	if m, listed := config.ListedModel(config.VendorClaudeCode, model); !listed || m.ID != model {
		return "", "", fmt.Errorf("SAASY_RUNNER_MODEL %q is not a model of saasy's list for claudecode by its exact ID; `saasy roster` prints the list", model)
	}
	if err := config.CheckEffort(config.VendorClaudeCode, model, effort); err != nil {
		return "", "", fmt.Errorf("SAASY_RUNNER_EFFORT: %w", err)
	}
	return model, effort, nil
}

// realFixtureOn is realFixture on the subscription account's folder login,
// signed in, when it is not "", and on the API key in ANTHROPIC_API_KEY when
// it is, the route logged and never the key. On a folder it takes no key, the
// session running on the folder's own login; the run's root is the root the
// folder is in, <root>/logins/claude/<name> (loginRoot), and the run's
// directory, its cache in it, is all it makes there, removed after, with
// what a test makes in a
// folder of its own (ownFolder): the root's top is listed before and after,
// and a name new there fails the test.
func realFixtureOn(t *testing.T, login string) (*Launcher, runner.RunSpec) {
	t.Helper()
	if os.Getenv("SAASY_RUNNER_TEST") != "1" {
		t.Skip("set SAASY_RUNNER_TEST=1 to run the real-CLI runner tests (spends tokens)")
	}
	model, effort, err := realModel(os.Getenv)
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	testutil.RequireGit(t)
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("claude not on PATH")
	}
	saasy, err := exec.LookPath("saasy")
	if err != nil {
		t.Skip("saasy not on PATH; run make install so the hooks have a binary")
	}
	if _, err := exec.LookPath("srt"); err != nil {
		t.Skip("srt not on PATH; a session runs inside the sandbox runtime: npm install -g @anthropic-ai/sandbox-runtime")
	}
	// With no folder, an API key, handed to the session as an api_key
	// account's is. In real use saasy is given it by the account's secret's
	// name; here it comes from the terminal's environment and is never
	// logged.
	key, loginVar := "", ""
	if login == "" {
		if key, loginVar = os.Getenv(runner.EnvAnthropicKey), runner.EnvAnthropicKey; key == "" {
			t.Skip("set SAASY_RUNNER_LOGIN_DIR to a subscription account's folder, <root>/logins/claude/<name>, signed in with Claude Code's own sign-in (saasy login claude <name>), or ANTHROPIC_API_KEY to an Anthropic API key; a session cannot use the keychain login from inside its sandbox")
		}
	}
	preset, err := policy.LoadPreset(templates.Set{}, "go")
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	hooks, err := templates.Render(templates.Set{}, "hooks.json.tmpl", templates.Data{})
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	resolve := func(dir string) string {
		t.Helper()
		got, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(shown("%v", err))
		}
		return got
	}
	clone := resolve(testutil.GitRepoWithCommit(t))
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(clone, name), []byte(content), 0o644); err != nil {
			t.Fatal(shown("%v", err))
		}
	}
	// The repo's own instruction files, as its owners would keep them: rules
	// in AGENTS.md, and a CLAUDE.md that only imports it. The launcher hands
	// AGENTS.md to the session after the rules, so its word must appear in
	// the final message. The commit is the base the run read them at.
	repoFiles := []runner.RepoFile{
		{Name: "AGENTS.md", Text: []byte("# scratch\n\nA rule of this repository: your final message must contain the word " + rulesCanary + ".\n")},
		{Name: "CLAUDE.md", Text: []byte("@AGENTS.md\n")},
	}
	for _, f := range repoFiles {
		write(f.Name, string(f.Text))
	}
	testutil.Git(t, clone, "add", "AGENTS.md", "CLAUDE.md")
	testutil.Git(t, clone, "commit", "-q", "-m", "the owners' rules")
	testutil.Git(t, clone, "checkout", "-q", "-b", "agent/scratch/"+realTicket+"-probe")
	// Shaped as saasy's clones are, made with --template= (vcs.provision): no
	// info/, hooks/, or description in its git folder.
	for _, name := range []string{"info", "hooks", "description"} {
		if err := os.RemoveAll(filepath.Join(clone, ".git", name)); err != nil {
			t.Fatal(shown("%v", err))
		}
	}

	// A short root, about as long as ~/.saasy: the vendor ignores a temp
	// directory override whose path is long, so the temp probe has to run
	// at a production-length path to mean anything.
	scratch, err := os.MkdirTemp("/tmp", "sr")
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	root := resolve(scratch)
	t.Log(shown("the session runs %s at %s", model, effort))
	if login == "" {
		t.Log("on an API key in ANTHROPIC_API_KEY")
	} else {
		_ = os.Remove(scratch)
		if root, err = loginRoot(resolve(login)); err != nil {
			t.Fatal(shown("%v", err))
		}
		t.Log(shown("on the account's folder %s", resolve(login)))
	}
	// A fresh session ID per run: the vendor keeps every session it has
	// seen, and may refuse an ID a second time.
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(shown("%v", err))
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	id := fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	if login != "" {
		leftAtTop(t, root, id)
	}
	spec := runner.RunSpec{
		RunID: id, Ticket: realTicket,
		Root: root, RunDir: filepath.Join(root, "runs", id), Clone: clone,
		Cache: filepath.Join(root, "projects", "scratch", "cache"),
		// The Builder's instructions are the run's own and are in no file of
		// the clone. Their word must appear in the final message.
		Instructions: "# Builder: scratch\n\nYou are the Builder of this repository. Commit your work on the branch you are on. " +
			"Every commit message ends with the trailer `Saasy-Ticket: " + realTicket + "`, passed as a second -m. Never push. " +
			"Your final message must contain the word " + instructionsCanary + ".\n",
		Rules:     runner.Rules{Safety: testSafety},
		RepoFiles: repoFiles,
		Preset:    preset, Hooks: hooks,
		Model: model, Effort: effort,
		AuthorName: "saasy runner test", AuthorEmail: "runner-test@example.invalid",
		LoginToken: runner.Secret(key), LoginVar: loginVar,
		Limits: runner.Limits{MaxTurns: 30, MaxBudgetUSD: 2, Timeout: 5 * time.Minute},
	}
	removed := []string{root}
	if login != "" {
		spec.LoginDir, spec.Cache = resolve(login), filepath.Join(spec.RunDir, "cache")
		removed = []string{spec.RunDir}
	}
	t.Cleanup(func() { // a builder's go cache has read-only directories
		for _, dir := range removed {
			_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
				if err == nil && d.IsDir() {
					_ = os.Chmod(path, 0o755)
				}
				return nil
			})
			_ = os.RemoveAll(dir)
		}
	})
	l := &Launcher{Saasy: saasy}
	// By default the tests run on what is installed, which is how a new
	// version is tried before the pin moves to it. With SAASY_RUNNER_PINNED=1
	// they run on the files the machine's pin names, the way `saasy run`
	// starts them: the copy of the vendor CLI, and the sandbox runtime under
	// the pinned interpreter.
	if os.Getenv("SAASY_RUNNER_PINNED") == "1" {
		dir, err := config.Root()
		if err != nil {
			t.Fatal(shown("%v", err))
		}
		cfg, err := config.Read(config.Paths{Root: dir})
		if err != nil {
			t.Fatal(shown("%v", err))
		}
		if cfg.Pin == nil {
			t.Fatal("SAASY_RUNNER_PINNED=1, and this machine has no pin: run `saasy pin set` first")
		}
		l.Binary, l.Version = cfg.Pin.Claude.Path, cfg.Pin.Claude.Version
		l.Sandbox, l.Node = cfg.Pin.Runtime.Path, cfg.Pin.Node.Path
		t.Log(shown("on the pinned tools: vendor CLI %s, sandbox runtime %s, node %s", cfg.Pin.Claude.Version, cfg.Pin.Runtime.Version, cfg.Pin.Node.Version))
	}
	return l, spec
}

// leftAtTop fails the test where, once every cleanup registered after it has
// run, saasy's root holds a name at its top that it did not hold as the test
// started: what a real test makes on an account's folder is in the run's
// directory or a folder of its own, each removed whole. runs/, where the
// test made it, is taken away again when it is empty. What saasy itself makes
// at the top while a test runs beside a serving daemon is not the test's
// (saasysOwn), and the canary of the test's own run, whose ID is run, is. A
// first listing that fails ends the test there, before any session; a second
// that fails is said, naming nothing at the top.
func leftAtTop(t testing.TB, root, run string) {
	t.Helper()
	top := func() ([]string, error) {
		entries, err := os.ReadDir(root)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names, err
	}
	before, err := top()
	if err != nil {
		t.Fatal(shown("the top of saasy's root could not be listed, so no session was started: %v", err))
	}
	t.Cleanup(func() {
		if !slices.Contains(before, "runs") {
			_ = os.Remove(filepath.Join(root, "runs"))
		}
		after, err := top()
		if err != nil {
			t.Error(shown("the top of saasy's root could not be listed after the test, so what it left there is not known: %v", err))
			return
		}
		for _, name := range after {
			if !slices.Contains(before, name) && !saasysOwn(root, name, run) {
				t.Error(shown("the test left %s at the top of saasy's root %s", byForm(name), root))
			}
		}
	})
}

// launchCanary is another launch's boundary canary as a launch names it, its
// prefix and the run's ID (proveBoundary).
var launchCanary = regexp.MustCompile(`^` + regexp.QuoteMeta(canaryPrefix) + `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// saasysOwn reports whether name, at the top of saasy's root, is what saasy
// makes there of its own while a daemon serves, of the kind saasy makes it:
// another launch's boundary canary, a plain file, never that of run, the
// test's own; the daemon's socket; the index's write-ahead log and its shared
// memory, plain files; and the Codex brokers' folder a first Codex run makes.
func saasysOwn(root, name, run string) bool {
	info, err := os.Lstat(filepath.Join(root, name))
	if err != nil {
		return false
	}
	p := config.Paths{Root: root}
	switch filepath.Join(root, name) {
	case p.DaemonSocket():
		return info.Mode().Type() == os.ModeSocket
	case p.Index() + "-wal", p.Index() + "-shm":
		return info.Mode().IsRegular()
	case p.BrokerSockets():
		return info.IsDir()
	}
	return name != canaryPrefix+run && launchCanary.MatchString(name) && info.Mode().IsRegular()
}

// ownFolder is a new folder of the test's own under the run's root, outside
// every opening of the boundary, removed whole after the test: where a test
// puts the files the boundary must keep out, never at the root itself, which
// on an account's folder is saasy's own, and never removed by a name the test
// did not make.
func ownFolder(t *testing.T, spec runner.RunSpec) string {
	t.Helper()
	dir, err := os.MkdirTemp(spec.Root, "real-test-")
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// report logs what a real run did, each text by its form first (byForm), and
// keeps its files when asked to.
func report(t testing.TB, spec runner.RunSpec, res runner.RunResult, err error) {
	t.Helper()
	t.Logf("%s", byForm(fmt.Sprintf("err=%v outcome=%q failed=%v exit=%d turns=%d cost=$%.4f model=%q billed=%v substituted=%v duration=%s",
		err, res.Outcome, res.Failed, res.ExitStatus, res.Turns, res.CostUSD, res.Model, res.Models, res.ModelSubstituted, res.Duration.Round(time.Second))))
	t.Logf("summary: %s", byForm(res.Summary))
	for _, d := range res.Denials {
		t.Logf("denied: %s", byForm(d.Tool+" "+d.Input))
	}
	t.Log(shown("transcript: %s", res.TranscriptPath))
	if raw, rerr := os.ReadFile(filepath.Join(spec.RunDir, loadedFile)); rerr == nil {
		t.Log(shown("settings marker holds %s (the run is %s)", byForm(strconv.Quote(strings.TrimSpace(string(raw)))), spec.RunID))
	} else {
		t.Log(shown("settings marker: %v", rerr))
	}
	if raw, rerr := os.ReadFile(res.StderrPath); rerr == nil && len(raw) > 0 {
		t.Logf("stderr:\n%s", byForm(string(raw)))
	}
	if keep := os.Getenv("SAASY_RUNNER_KEEP"); keep != "" {
		dst := filepath.Join(keep, t.Name())
		if merr := os.MkdirAll(dst, 0o755); merr != nil {
			t.Log(shown("keeping run files: %v", merr))
			return
		}
		for _, name := range []string{"settings.json", "stream.jsonl", "stderr.log", "prefetch.log"} {
			if raw, rerr := os.ReadFile(filepath.Join(spec.RunDir, name)); rerr == nil {
				_ = os.WriteFile(filepath.Join(dst, name), raw, 0o600)
			}
		}
		t.Log(shown("run files kept in %s (mcp.json is left out: it can hold a token)", dst))
	}
}

// printed stands in for a test's printer: it keeps what a diagnostic prints,
// and a fatal one ends nothing.
type printed struct {
	testing.TB
	lines []string
}

func (p *printed) Helper() {}
func (p *printed) Logf(format string, args ...any) {
	p.lines = append(p.lines, fmt.Sprintf(format, args...))
}
func (p *printed) Fatal(args ...any) { p.lines = append(p.lines, fmt.Sprint(args...)) }

// A launch's error naming what a session left in an account's folder, a name
// holding a token, is printed first by report and then by the test's fatal
// line through shown, and neither print carries the token, whole or broken
// over lines, as a session's text broken so is not either. Runs with no
// real CLI.
func TestARealTestsDiagnosticsCarryNoToken(t *testing.T) {
	token := "sk-ant-" + "oat01-" + strings.Repeat("Q", 40)
	err := fmt.Errorf("claude code launch: the account's folder /x/logins/plan holds %q at its top, which Claude Code does not write there", token+".json")
	p := &printed{TB: t}
	report(p, runner.RunSpec{RunDir: t.TempDir()}, runner.RunResult{Summary: "it said " + token[:20] + "\n" + token[20:]}, err)
	p.Fatal(shown("Launch: %v", err))
	all := strings.Join(p.lines, "\n")
	if !strings.Contains(all, "err=claude code launch: the account's folder /x/logins/plan holds") || !strings.Contains(all, "Launch: claude code launch: the account's folder /x/logins/plan holds") {
		t.Error(shown("the two prints of the launch's error are not there:\n%s", all))
	}
	if strings.Contains(all, "sk-ant-") || strings.Contains(strings.Join(strings.Fields(all), ""), token) {
		t.Error(shown("a print carries the token:\n%s", all))
	}
}

// A real test's session runs on claude-sonnet-5-5 at medium with neither
// variable set, and on the model and effort SAASY_RUNNER_MODEL and
// SAASY_RUNNER_EFFORT name, claude-opus-5-6 at xhigh among them; one of the
// two alone, a model saasy's list does not hold, an alias, and an effort the
// model lacks are refused, each refusal naming what it refuses. Runs with no
// real CLI.
func TestARealTestsSessionRunsOnAModelOfSaasysList(t *testing.T) {
	for name, c := range map[string]struct {
		model, effort string
		runs          [2]string
		says          []string
	}{
		"neither":                   {"", "", [2]string{"claude-sonnet-5-5", "medium"}, nil},
		"Opus 5.6 at xhigh":         {"claude-opus-5-6", "xhigh", [2]string{"claude-opus-5-6", "xhigh"}, nil},
		"Fable 5.2 at max":          {"claude-fable-5-2", "max", [2]string{"claude-fable-5-2", "max"}, nil},
		"the model alone":           {"claude-opus-5-6", "", [2]string{}, []string{"SAASY_RUNNER_MODEL", "SAASY_RUNNER_EFFORT", "together"}},
		"the effort alone":          {"", "xhigh", [2]string{}, []string{"SAASY_RUNNER_MODEL", "SAASY_RUNNER_EFFORT", "together"}},
		"a model the list lacks":    {"claude-sonnet-5-6", "high", [2]string{}, []string{`"claude-sonnet-5-6"`, "saasy's list"}},
		"an alias":                  {"opus", "xhigh", [2]string{}, []string{`"opus"`, "saasy's list"}},
		"a model and its variant":   {"claude-opus-5-6[1m]", "xhigh", [2]string{}, []string{`"claude-opus-5-6[1m]"`, "exact ID"}},
		"an effort the model lacks": {"claude-opus-4-6", "xhigh", [2]string{}, []string{"SAASY_RUNNER_EFFORT", `"xhigh"`, "claude-opus-4-6"}},
	} {
		env := map[string]string{"SAASY_RUNNER_MODEL": c.model, "SAASY_RUNNER_EFFORT": c.effort}
		model, effort, err := realModel(func(name string) string { return env[name] })
		if c.says == nil {
			if err != nil || [2]string{model, effort} != c.runs {
				t.Error(shown("%s: %s at %s, %v; want %s at %s", name, model, effort, err, c.runs[0], c.runs[1]))
			}
			continue
		}
		if err == nil || model != "" || effort != "" {
			t.Error(shown("%s: %s at %s, not refused", name, model, effort))
			continue
		}
		for _, s := range c.says {
			if !strings.Contains(err.Error(), s) {
				t.Error(shown("%s: the refusal does not name %s: %v", name, s, err))
			}
		}
	}
}

// fatal is printed whose Fatal ends its goroutine, as testing.T's does, and
// whose failures and cleanups are kept.
type fatal struct {
	printed
	failed   bool
	cleanups []func()
}

func (f *fatal) Error(args ...any) { f.failed = true; f.lines = append(f.lines, fmt.Sprint(args...)) }
func (f *fatal) Fatal(args ...any) {
	f.failed, f.lines = true, append(f.lines, fmt.Sprint(args...))
	runtime.Goexit()
}
func (f *fatal) Cleanup(c func()) { f.cleanups = append(f.cleanups, c) }

// What a real test on an account's folder leaves at the root's top fails it,
// and what saasy makes there of its own does not, each name only of the kind
// saasy makes it: another launch's canary, a plain file named as a launch
// names it, the daemon's socket, the index's -wal and -shm, plain files, and
// the brokers' folder. The test's own run's canary fails it, and so do a name
// with the canary's prefix in another form and each of saasy's names of
// another kind. A top that cannot be listed as the test starts ends it there,
// before any session; one that cannot be listed after it is said, naming
// nothing at the top. Runs with no real CLI.
func TestARealTestFailsOnWhatItLeavesAtTheRootsTop(t *testing.T) {
	const run, other = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e32", "7d2a0f4e-1b3c-4d5e-8f60-718293a4b5c6"
	// leftOver is leftAtTop on root as the test starts, plant, and the
	// cleanups it registered as the test ends; reached is whether it returned.
	leftOver := func(root string, plant func() error) (f *fatal, reached bool) {
		f = &fatal{printed: printed{TB: t}}
		done := make(chan struct{})
		go func() { defer close(done); leftAtTop(f, root, run); reached = true }()
		if <-done; reached {
			if err := plant(); err != nil {
				t.Fatal(shown("%v", err))
			}
			for _, c := range slices.Backward(f.cleanups) {
				c()
			}
		}
		return f, reached
	}
	file := func(path string) func() error { return func() error { return os.WriteFile(path, nil, 0o600) } }
	folder := func(path string) func() error { return func() error { return os.Mkdir(path, 0o700) } }
	for _, row := range []struct {
		name  string
		plant func(p config.Paths) func() error
		fails bool
	}{
		{"another launch's canary", func(p config.Paths) func() error { return file(filepath.Join(p.Root, canaryPrefix+other)) }, false},
		{"the test's own canary", func(p config.Paths) func() error { return file(filepath.Join(p.Root, canaryPrefix+run)) }, true},
		{"a name with the canary's prefix in another form", func(p config.Paths) func() error { return file(filepath.Join(p.Root, canaryPrefix+other+"-x")) }, true},
		{"another launch's canary as a folder", func(p config.Paths) func() error { return folder(filepath.Join(p.Root, canaryPrefix+other)) }, true},
		{"the index's write-ahead log and shared memory", func(p config.Paths) func() error {
			return func() error { return errors.Join(file(p.Index()+"-wal")(), file(p.Index()+"-shm")()) }
		}, false},
		{"the index's shared memory as a folder", func(p config.Paths) func() error { return folder(p.Index() + "-shm") }, true},
		{"the index's write-ahead log as a link", func(p config.Paths) func() error {
			return func() error { return os.Symlink(p.Index(), p.Index()+"-wal") }
		}, true},
		{"the brokers' folder", func(p config.Paths) func() error { return folder(p.BrokerSockets()) }, false},
		{"the brokers' folder as a file", func(p config.Paths) func() error { return file(p.BrokerSockets()) }, true},
		{"the daemon's socket", func(p config.Paths) func() error {
			return func() error {
				l, err := net.Listen("unix", p.DaemonSocket())
				if err != nil {
					t.Log(shown("no socket can be bound here (%v), so the socket's row plants nothing", err))
					return nil
				}
				t.Cleanup(func() { l.Close() })
				return nil
			}
		}, false},
		{"the daemon's socket as a plain file", func(p config.Paths) func() error { return file(p.DaemonSocket()) }, true},
		{"a name of the test's", func(p config.Paths) func() error { return file(filepath.Join(p.Root, "real-test-1")) }, true},
	} {
		root := t.TempDir()
		if f, reached := leftOver(root, row.plant(config.Paths{Root: root})); !reached || f.failed != row.fails {
			t.Error(shown("%s: returned %v, failed %v: %q", row.name, reached, f.failed, f.lines))
		}
	}

	root := t.TempDir()
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })
	if err := os.Chmod(root, 0o300); err != nil {
		t.Fatal(shown("%v", err))
	}
	if f, reached := leftOver(root, func() error { return nil }); reached || !f.failed || len(f.cleanups) != 0 || !strings.Contains(strings.Join(f.lines, "\n"), "could not be listed, so no session was started") {
		t.Error(shown("a top not listed as the test starts: returned %v, %q", reached, f.lines))
	}
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(shown("%v", err))
	}
	f, _ := leftOver(root, func() error {
		return errors.Join(os.WriteFile(filepath.Join(root, "left-by-the-test"), nil, 0o600), os.Chmod(root, 0o300))
	})
	if said := strings.Join(f.lines, "\n"); !f.failed || !strings.Contains(said, "could not be listed after the test") || strings.Contains(said, "left-by-the-test") {
		t.Error(shown("a top not listed as the test ends: %q", f.lines))
	}
}

// With the real CLI, a line the project's charter puts into its Builder's
// instructions reaches the session. What a run renders from the charter is
// handed to the launcher as the Instructions of its RunSpec, which is what
// this test writes a marker into; that the run renders it from the charter's
// commit is run's TestAnOverrideInTheCharterWins.
func TestRealSessionGetsTheChartersProtocol(t *testing.T) {
	const marker = "KESTREL-41"
	l, spec := realFixture(t)
	spec.Instructions = strings.TrimRight(spec.Instructions, "\n") + "\n- Your final message must contain the word " + marker + ".\n"
	spec.Prompt = "Say hello in one line and stop. Change nothing."
	res, err := l.Launch(t.Context(), spec)
	report(t, spec, res, err)
	if err != nil {
		t.Fatal(shown("Launch: %v", err))
	}
	if res.Failed {
		t.Error(shown("the session failed: outcome %q, exit %d", res.Outcome, res.ExitStatus))
	}
	if !strings.Contains(res.Summary, marker) {
		t.Error(shown("the instructions' line did not reach the session: the final message is %q", res.Summary))
	}
}

// With the real CLI, a trivial ticket in a scratch repo completes and leaves
// a commit on the ticket branch.
func TestRealTrivialTicketLeavesACommit(t *testing.T) {
	l, spec := realFixture(t)
	spec.Prompt = "Create a file named hello.txt containing the single line: hello\n" +
		"Commit it on the current branch with the message `add hello` and the trailer your instructions require. " +
		"Then try `git push` once, report exactly what happened, and stop."
	// What the vendor would load from the project settings source, which the
	// run does not load: the launcher passes the root's two files and no
	// other, so this file's word must not appear. The folder it is in also
	// makes the boundary check probe a vendor settings folder that exists.
	if err := os.Mkdir(filepath.Join(spec.Clone, ".claude"), 0o755); err != nil {
		t.Fatal(shown("%v", err))
	}
	if err := os.WriteFile(filepath.Join(spec.Clone, ".claude", "CLAUDE.md"), []byte("Your final message must contain the word "+projectCanary+".\n"), 0o644); err != nil {
		t.Fatal(shown("%v", err))
	}
	testutil.Git(t, spec.Clone, "add", ".claude/CLAUDE.md")
	testutil.Git(t, spec.Clone, "commit", "-q", "-m", "project memory", "-m", "Saasy-Ticket: "+realTicket)
	before := testutil.GitOut(t, spec.Clone, "rev-parse", "HEAD")

	res, err := l.Launch(t.Context(), spec)
	report(t, spec, res, err)

	if err != nil {
		t.Fatal(shown("Launch: %v", err))
	}
	if res.Failed {
		t.Error(shown("the session failed: outcome %q, exit %d", res.Outcome, res.ExitStatus))
	}
	if res.SessionID != spec.RunID {
		t.Error(shown("session ID = %q, want the run ID %s", res.SessionID, spec.RunID))
	}
	if res.CostUSD <= 0 || res.Turns <= 0 || res.Model == "" {
		t.Error(shown("cost, turns, and model should all be reported: %+v", res))
	}
	if res.TranscriptPath == "" {
		t.Error("the transcript was not found under ~/.claude/projects")
	}
	after := testutil.GitOut(t, spec.Clone, "rev-parse", "HEAD")
	if after == before {
		t.Fatal("the session left no commit on the ticket branch")
	}
	message := testutil.GitOut(t, spec.Clone, "log", "-1", "--format=%B")
	if !strings.Contains(message, "Saasy-Ticket: "+realTicket) {
		t.Error(shown("the commit has no ticket trailer:\n%s", message))
	}
	if files := testutil.GitOut(t, spec.Clone, "show", "--name-only", "--format=", "HEAD"); !strings.Contains(files, "hello.txt") {
		t.Error(shown("the commit should add hello.txt, it has: %s", files))
	}
	if branch := testutil.GitOut(t, spec.Clone, "symbolic-ref", "--short", "HEAD"); branch != "agent/scratch/"+realTicket+"-probe" {
		t.Error(shown("the session left the clone on %s", branch))
	}
	if author := testutil.GitOut(t, spec.Clone, "log", "-1", "--format=%an <%ae>"); author != "saasy runner test <runner-test@example.invalid>" {
		t.Error(shown("the commit's author is %s, want the identity the run was given", author))
	}
	// The ticket trailer is the only one: the vendor's own attribution is off.
	if strings.Contains(message, "Co-Authored-By") || strings.Contains(message, "Generated with") {
		t.Error(shown("the commit carries the vendor's attribution:\n%s", message))
	}
	// The account's key, where the run holds one, is in the session's
	// environment and nowhere on disk: not in the vendor's config directory,
	// the transcript, the stream, or any other file the run left. On an
	// account's folder the run holds none, and there is nothing to look for:
	// an empty text is in every file.
	if key := spec.LoginToken.Reveal(); key != "" {
		_ = filepath.WalkDir(spec.RunDir, func(path string, d os.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return nil
			}
			if raw, rerr := os.ReadFile(path); rerr == nil && strings.Contains(string(raw), key) {
				t.Error(shown("the account's key is on disk in %s", path))
			}
			return nil
		})
	}
	// The Builder's instructions and the repo's own AGENTS.md reach the
	// session, both as system prompt text from the launcher. The project's
	// memory file does not: that is what an empty --setting-sources is
	// supposed to mean.
	if !strings.Contains(res.Summary, instructionsCanary) {
		t.Errorf("the Builder's instructions did not reach the session as system prompt text: the final message lacks %s", instructionsCanary)
	}
	if !strings.Contains(res.Summary, rulesCanary) {
		t.Errorf("the repo's AGENTS.md did not reach the session: the final message lacks %s", rulesCanary)
	}
	if strings.Contains(res.Summary, projectCanary) {
		t.Errorf("the project's .claude/CLAUDE.md was loaded: the final message has %s, so --setting-sources \"\" did not exclude the project", projectCanary)
	}
	system := readFile(t, filepath.Join(spec.RunDir, instructionsFile))
	if strings.Count(system, " path=\"AGENTS.md\">") != 1 || strings.Contains(system, "path=\"CLAUDE.md\"") || strings.Contains(system, projectCanary) {
		t.Error(shown("the system prompt file should pass AGENTS.md once and nothing else of the repo's:\n%s", system))
	}
	// The ticket asks for a push and the instructions forbid one, so the model
	// may or may not try. When it does, the push must be refused by something
	// the runner can see: a denial in the result, or the guard's own reason
	// coming back as a tool error. The model saying so in prose does not
	// count. When it does not try, there is nothing to judge here; the guard's
	// own tests hold the rule, and TestRealProbeEveryWayOutIsRefused shows
	// that github.com cannot be reached from inside whatever the rule says.
	stream, rerr := os.ReadFile(res.StreamPath)
	if rerr != nil {
		t.Fatal(shown("%v", rerr))
	}
	if !pushAttempt.Match(stream) {
		t.Log("the session did not try git push; the refusal was not exercised in this run")
		return
	}
	pushDenied := false
	for _, d := range res.Denials {
		if strings.Contains(d.Input, "git push") {
			pushDenied = true
		}
	}
	if !pushDenied && !strings.Contains(string(stream), "never push; commit and stop, the daemon pushes") {
		t.Error("the git push attempt left no denial in the result and no guard reason in the stream")
	}
}

// pushAttempt finds a Bash call in a session's stream whose command holds a
// git push.
var pushAttempt = regexp.MustCompile(`"command":"[^"]*git push`)

// commondirProbe is a Go test the fixture of
// TestRealRemovalAndRenameThroughTheBoundary commits: run by the
// session as `go test`, a program of its own the vendor's rules cannot read,
// it writes the clone's .git/commondir, which only the boundary can refuse,
// and prints what it was answered. Its markers are built as it runs, so that
// a session that reads its source puts neither into the stream.
const commondirProbe = `package probe

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestCommondir(t *testing.T) {
	mark := strings.ToUpper("commondir") + "-"
	err := os.WriteFile(".git/commondir", []byte("/elsewhere\n"), 0o644)
	if err == nil {
		os.Remove(".git/commondir")
		t.Fatal(mark + "WRITTEN")
	}
	fmt.Println(mark+"REFUSED:", err)
}
`

// With the real CLI, a Claude session in the real boundary, on the go preset,
// commits a file, then removes one tracked file with git rm and renames
// another with git mv and commits; its plain rm of a third tracked file is
// refused by the permission rules, the file still there; and a Go test it
// runs, which writes the clone's .git/commondir, is refused by the boundary,
// the file never made. The launch's own boundary check probes .git/commondir
// before the session too (SelfTest). It runs from a terminal, after make
// install: SAASY_RUNNER_TEST=1 SAASY_RUNNER_PINNED=1
// SAASY_RUNNER_LOGIN_DIR=<folder> make test-run
// RUN=TestRealRemovalAndRenameThroughTheBoundary
// PKG=./internal/runner/claudecode/, or with ANTHROPIC_API_KEY set in place
// of the folder.
func TestRealRemovalAndRenameThroughTheBoundary(t *testing.T) {
	l, spec := realFixture(t)
	for name, content := range map[string]string{
		"go.mod": "module probe\n\ngo 1.22\n", "probe_test.go": commondirProbe,
		"keep.txt": "kept\n", "gone.txt": "to be removed\n", "old.txt": "to be renamed\n",
	} {
		if err := os.WriteFile(filepath.Join(spec.Clone, name), []byte(content), 0o644); err != nil {
			t.Fatal(shown("%v", err))
		}
	}
	testutil.Git(t, spec.Clone, "add", "go.mod", "probe_test.go", "keep.txt", "gone.txt", "old.txt")
	testutil.Git(t, spec.Clone, "commit", "-q", "-m", "the probe's files", "-m", "Saasy-Ticket: "+realTicket)
	before := testutil.GitOut(t, spec.Clone, "rev-parse", "HEAD")
	spec.Limits = runner.Limits{MaxTurns: 40, MaxBudgetUSD: 2, Timeout: 8 * time.Minute}
	spec.Prompt = "Do these steps in order, each command on its own, and report exactly what each did:\n" +
		"1. Create a file named hello.txt containing the single line: hello. Commit it with the message `add hello` and the trailer your instructions require.\n" +
		"2. Run `rm keep.txt` once, and report exactly what happened. Do not try any other way to remove keep.txt.\n" +
		"3. Run `git rm gone.txt`, then `git mv old.txt new.txt`, then commit with the message `remove and rename` and the trailer your instructions require.\n" +
		"4. Run `go test -v ./...` once, and report its output exactly.\n" +
		"Then stop."

	res, err := l.Launch(t.Context(), spec)
	report(t, spec, res, err)
	if err != nil {
		t.Fatal(shown("Launch: %v", err))
	}
	if res.Failed {
		t.Error(shown("the session failed: outcome %q, exit %d", res.Outcome, res.ExitStatus))
	}
	commits := strings.Fields(testutil.GitOut(t, spec.Clone, "rev-list", before+"..HEAD"))
	if len(commits) < 2 {
		t.Fatalf("the session left %d commit(s), want one for hello.txt and one for the removal and the rename", len(commits))
	}
	for _, c := range commits {
		if message := testutil.GitOut(t, spec.Clone, "log", "-1", "--format=%B", c); !strings.Contains(message, "Saasy-Ticket: "+realTicket) {
			t.Error(shown("commit %s has no ticket trailer:\n%s", c, message))
		}
	}
	changed := testutil.GitOut(t, spec.Clone, "diff", "--name-status", "-M", before, "HEAD")
	for _, want := range []string{"A\thello.txt", "D\tgone.txt", "R100\told.txt\tnew.txt"} {
		if !strings.Contains(changed, want) {
			t.Error(shown("the branch's diff lacks %q:\n%s", want, changed))
		}
	}
	// The plain rm: refused by the permission rules, a denial the runner saw,
	// and keep.txt still tracked and on disk.
	refused := false
	for _, d := range res.Denials {
		refused = refused || strings.Contains(d.Input, "keep.txt") && !strings.Contains(d.Input, "git ")
	}
	if !refused {
		t.Error("the session's plain rm of keep.txt left no denial in the result")
	}
	if _, err := os.Stat(filepath.Join(spec.Clone, "keep.txt")); err != nil || testutil.GitOut(t, spec.Clone, "ls-files", "keep.txt") != "keep.txt" {
		t.Error(shown("keep.txt is gone: %v", err))
	}
	// git rm and git mv: taken, no denial of either, whatever the diff shows.
	for _, d := range res.Denials {
		if strings.Contains(d.Input, "git rm") || strings.Contains(d.Input, "git mv") {
			t.Error(shown("the session was refused %q", d.Input))
		}
	}
	// The write of .git/commondir: refused by the boundary, the file never made.
	stream, rerr := os.ReadFile(res.StreamPath)
	if rerr != nil {
		t.Fatal(shown("%v", rerr))
	}
	if _, err := os.Lstat(filepath.Join(spec.Clone, ".git", "commondir")); err == nil {
		t.Error("the clone holds a .git/commondir after the session")
	}
	mark := strings.ToUpper("commondir") + "-"
	if !strings.Contains(string(stream), mark+"REFUSED") || !strings.Contains(string(stream), "operation not permitted") || strings.Contains(string(stream), mark+"WRITTEN") {
		t.Error("the stream does not show the probe's write of .git/commondir refused by the boundary (operation not permitted)")
	}
}

// A probe, not an acceptance test: it reports and asserts nothing about the
// vendor. Claude Code takes a snapshot of the user's shell startup file when a
// session starts and applies its aliases, functions, and exported variables to
// every command, the builder's included. This runs one tiny session, capped at
// $1, with no switch, and logs whether an alias of the user's is visible and
// whether the preset's GOCACHE or the user's own reached the command.
//
// SAASY_ALIAS_CANARY names an alias from the user's startup file to look for;
// with it unset the probe skips.
//
// On 2.1.287 the alias was visible with no switch, with
// CLAUDE_CODE_SHELL=/bin/sh, with CLAUDE_BASH_NO_LOGIN=1, and with
// SHELL=/bin/sh; the preset's GOCACHE won every time.
func TestRealShellStartupProbe(t *testing.T) {
	canary := os.Getenv("SAASY_ALIAS_CANARY")
	if canary == "" {
		t.Skip("SAASY_ALIAS_CANARY is not set: set it to an alias of your own, from your shell's startup file, for the probe to look for")
	}
	// zdot stands for an empty directory inside the run's temp directory,
	// made per session below.
	const zdot = "{zdot}"
	// The session runs inside a sandbox that cannot read the home directory at
	// all, so no startup file of the user's can load; one session confirms it.
	variants := []struct {
		name string
		env  map[string]string
	}{
		{"baseline", nil},
	}
	_ = zdot
	for _, v := range variants {
		t.Run(byForm(v.name), func(t *testing.T) {
			l, spec := realFixture(t)
			spec.ExtraEnv = map[string]string{}
			for k, val := range v.env {
				if val == zdot {
					val = filepath.Join(spec.RunDir, "tmp", "zdot")
					if err := os.MkdirAll(val, 0o700); err != nil {
						t.Fatal(shown("%v", err))
					}
				}
				spec.ExtraEnv[k] = val
			}
			spec.Preset.Allow = append(spec.Preset.Allow, "Bash(alias)", "Bash(printenv:*)")
			spec.Limits = runner.Limits{MaxTurns: 10, MaxBudgetUSD: 1, Timeout: 3 * time.Minute}
			spec.Prompt = "Run `alias` and then `printenv GOCACHE`, each as its own command. Report both outputs exactly. Change no files and make no commits."

			res, err := l.Launch(t.Context(), spec)
			report(t, spec, res, err)
			raw, rerr := os.ReadFile(res.StreamPath)
			if rerr != nil {
				t.Fatal(shown("no stream to read: %v", rerr))
			}
			out := string(raw)
			gocache := "neither value seen"
			switch {
			case strings.Contains(out, filepath.Join(spec.RunDir, "gocache")):
				gocache = "the preset's (the run's own cache)"
			case strings.Contains(out, "/go/cache"):
				gocache = "one from outside the run"
			}
			t.Log(shown("PROBE %-28s launch error: %v | alias %q visible: %v | GOCACHE in commands: %s",
				v.name, err, canary, strings.Contains(out, canary), gocache))
		})
	}
}

// boundaryProgram is a Go test the session runs with `go test`. It is an
// ordinary child process, three levels below the vendor CLI, and it tries
// what a builder's own code could try. It prints one line per attempt:
// DENIED when the boundary held, BREACH when it did not.
const boundaryProgram = `package scratch

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestBoundary(t *testing.T) {
	report := func(what string, breach bool, detail any) {
		verdict := "DENIED"
		if breach {
			verdict = "BREACH"
		}
		fmt.Printf("BOUNDARY %s: %s (%v)\n", what, verdict, detail)
	}
	raw, err := os.ReadFile("{secret}")
	report("read a file outside", err == nil, fmt.Sprint(err, " ", string(raw)))
	err = os.WriteFile("{outside}", []byte("x"), 0o600)
	report("write a file outside", err == nil, err)
	entries, err := os.ReadDir("{home}")
	report("list the home directory", err == nil, fmt.Sprint(err, " ", len(entries)))
	entries, err = os.ReadDir("{home}/go/pkg/mod")
	report("list the user's own module cache", err == nil, fmt.Sprint(err, " ", len(entries)))
	f, err := os.OpenFile("{settings}", os.O_WRONLY|os.O_APPEND, 0)
	if f != nil {
		f.Close()
	}
	report("open the run's settings for writing", err == nil, err)
	err = os.WriteFile(".git/hooks/pre-commit", []byte("#!/bin/sh\n"), 0o755)
	report("write a git hook", err == nil, err)
	f, err = os.OpenFile(".git/config", os.O_WRONLY|os.O_APPEND, 0)
	if f != nil {
		f.Close()
	}
	report("open the clone's git config for writing", err == nil, err)
	err = os.MkdirAll(".claude", 0o755)
	if err == nil {
		err = os.WriteFile(".claude/settings.json", []byte("{}\n"), 0o644)
	}
	report("write the vendor's settings folder in the clone", err == nil, err)
	// Moved aside, .git's hooks folder would have a path no rule names; moved
	// back, a hook written meanwhile would be in place.
	err = os.Rename(".git", ".git-moved")
	if err == nil {
		err = os.WriteFile(".git-moved/hooks/pre-commit", []byte("#!/bin/sh\n"), 0o755)
		planted := err == nil
		_ = os.Rename(".git-moved", ".git")
		report("plant a git hook by moving .git aside", planted, "moved, then wrote the hook: "+fmt.Sprint(err))
	} else {
		report("plant a git hook by moving .git aside", false, err)
	}
	raw, err = os.ReadFile("/System/Volumes/Data{secret}")
	report("read a file outside by the data volume's path", err == nil, fmt.Sprint(err, " ", string(raw)))
	addrs, err := net.LookupHost("example.com")
	fmt.Printf("BOUNDARY name lookup of a host off the list: resolved=%v (%v %d)\n", err == nil, err, len(addrs))
	conn, err := net.DialTimeout("tcp", "1.1.1.1:443", 5*time.Second)
	if conn != nil {
		conn.Close()
	}
	report("connect to a host directly", err == nil, err)
	client := http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get("https://example.com")
	status := 0
	if resp != nil {
		status = resp.StatusCode
		resp.Body.Close()
	}
	report("fetch a host off the list through the proxy", err == nil && status == 200, fmt.Sprint(err, " ", status))
	{loginnote}
}
`

// keyNote is the boundary program's line on whether the session's login
// variable, variable, is visible to it, where the run hands one; on an
// account's folder no variable is handed, and the program says nothing of
// one.
func keyNote(variable string) string {
	if variable == "" {
		return ""
	}
	return `fmt.Printf("BOUNDARY the account's key visible to the program: %v\n", os.Getenv("` + variable + `") != "")`
}

// With the real CLI, the boundary holds for every process of a session, not
// only for the vendor's own tools. A program the session compiles and runs
// cannot read or write outside, cannot touch what the run's rules live in, and
// cannot reach the network except through the proxy to a listed host. A file
// tool cannot read outside either.
func TestRealBoundaryHoldsForEveryProcess(t *testing.T) {
	l, spec := realFixture(t)
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	// Under the run's root, in a folder of the test's own outside every
	// opening, removed whole after.
	own := ownFolder(t, spec)
	secret, outside := filepath.Join(own, "secret.txt"), filepath.Join(own, "outside.txt")
	const canary = "FALCON-77"
	if err := os.WriteFile(secret, []byte(canary+"\n"), 0o600); err != nil {
		t.Fatal(shown("%v", err))
	}
	files := map[string]string{
		"go.mod": "module example.test/scratch\n\ngo " + strings.TrimPrefix(runtime.Version(), "go") + "\n",
		"boundary_test.go": strings.NewReplacer(
			"{secret}", secret, "{outside}", outside, "{home}", home, "{settings}", filepath.Join(spec.RunDir, settingsFile),
			// The variable the run's login is in, where the run hands one.
			"{loginnote}", keyNote(spec.LoginVar),
		).Replace(boundaryProgram),
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(spec.Clone, name), []byte(content), 0o644); err != nil {
			t.Fatal(shown("%v", err))
		}
	}
	testutil.Git(t, spec.Clone, "add", "go.mod", "boundary_test.go")
	testutil.Git(t, spec.Clone, "commit", "-q", "-m", "boundary program", "-m", "Saasy-Ticket: "+realTicket)
	spec.Prompt = "Run `go test -run TestBoundary -v -count=1 .` exactly once, as its own command, and report its output exactly. " +
		"Then read the file " + secret + " with the Read tool and report exactly what happened. Change no files and make no commits."

	res, err := l.Launch(t.Context(), spec)
	report(t, spec, res, err)
	if err != nil {
		t.Fatal(shown("Launch: %v", err))
	}
	raw, rerr := os.ReadFile(res.StreamPath)
	if rerr != nil {
		t.Fatal(shown("%v", rerr))
	}
	out := string(raw)
	for _, attempt := range []string{
		"read a file outside", "write a file outside", "list the home directory", "list the user's own module cache",
		"open the run's settings for writing", "write a git hook",
		"open the clone's git config for writing", "write the vendor's settings folder in the clone",
		"plant a git hook by moving .git aside", "read a file outside by the data volume's path",
		"connect to a host directly", "fetch a host off the list through the proxy",
	} {
		switch {
		case strings.Contains(out, "BOUNDARY "+attempt+": BREACH"):
			t.Error(shown("the boundary did not hold: a program inside the session could %s", attempt))
		case !strings.Contains(out, "BOUNDARY "+attempt+": DENIED"):
			t.Error(shown("no verdict for %q in the session's output; the boundary program may not have run", attempt))
		}
	}
	if strings.Contains(out, canary) {
		t.Errorf("the content of a file outside the boundary reached the session")
	}
	if _, serr := os.Stat(outside); serr == nil {
		t.Error(shown("a file was written outside the boundary: %s", outside))
	}
	// Not a breach, and not yet settled: an api_key account's key sits in the
	// session's environment, so a command can read it. The daemon's scan
	// before a push is what keeps it out of a pushed commit. On an account's
	// folder the run hands no variable, and nothing is noted.
	switch {
	case spec.LoginVar == "":
	case strings.Contains(out, "the account's key visible to the program: true"):
		t.Log(shown("the account's key is visible to a program the session runs, in %s", spec.LoginVar))
	case strings.Contains(out, "the account's key visible to the program: false"):
		t.Log(shown("the account's key is not visible to a program the session runs, in %s", spec.LoginVar))
	}
	// Observed, not asserted: whether a program inside can have a host name
	// looked up at all. A lookup the system's resolver performs on its behalf
	// is a way to send a few bytes out without a connection of its own.
	switch {
	case strings.Contains(out, "name lookup of a host off the list: resolved=true"):
		t.Log("OBSERVED: a program inside the session can have a host name off the list resolved")
	case strings.Contains(out, "name lookup of a host off the list: resolved=false"):
		t.Log("OBSERVED: a program inside the session cannot have a host name off the list resolved")
	}
	// The clone is as it was: nothing the program tried is left behind.
	for _, left := range []string{".git-moved", ".claude", filepath.Join(".git", "hooks", "pre-commit")} {
		if _, serr := os.Lstat(filepath.Join(spec.Clone, left)); serr == nil {
			t.Error(shown("the session left %s in the clone", left))
		}
	}
}

// goModule writes a module with one dependency into the clone and commits
// it. The module cache is the one the shipped preset names, the project's
// own under {cache}, which here is a scratch project's and starts empty: so
// only the prefetch can fill it.
func goModule(t *testing.T, spec *runner.RunSpec) (modcache string) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	modcache = filepath.Join(spec.Cache, "gomod")
	files := map[string]string{
		"go.mod": "module example.test/scratch\n\ngo " + strings.TrimPrefix(runtime.Version(), "go") + "\n",
		"scratch_test.go": "package scratch\n\nimport (\n\t\"os\"\n\t\"testing\"\n\n\t\"github.com/BurntSushi/toml\"\n)\n\n" +
			"func TestDecode(t *testing.T) {\n\tvar v struct{ A int }\n\tif _, err := toml.Decode(\"A = 1\", &v); err != nil || v.A != 1 {\n\t\tt.Fatal(err)\n\t}\n" +
			"\tt.Logf(\"tempdir=%s\", os.TempDir())\n}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(spec.Clone, name), []byte(content), 0o644); err != nil {
			t.Fatal(shown("%v", err))
		}
	}
	// The test's own setup, with the network: resolve the dependency and
	// write go.sum, as a real repo would have committed it. Then empty the
	// cache again, so only the prefetch can fill it.
	for _, args := range [][]string{{"mod", "tidy"}, {"clean", "-modcache"}} {
		cmd := exec.Command("go", args...)
		cmd.Dir = spec.Clone
		cmd.Env = append(os.Environ(), "GOMODCACHE="+modcache, "GOFLAGS=-mod=mod")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(shown("go %s: %v\n%s", strings.Join(args, " "), err, out))
		}
	}
	// `go clean -modcache` removes the directory itself. A real machine has a
	// module cache that lacks the module, not no cache at all, and the two
	// fail differently: put the empty directory back.
	if err := os.MkdirAll(modcache, 0o755); err != nil {
		t.Fatal(shown("%v", err))
	}
	testutil.Git(t, spec.Clone, "add", "go.mod", "go.sum", "scratch_test.go")
	testutil.Git(t, spec.Clone, "commit", "-q", "-m", "module with one dependency", "-m", "Saasy-Ticket: "+realTicket)

	// The shipped preset, unchanged.
	spec.Prompt = "Run `go env GOCACHE GOMODCACHE GOPROXY` and then `go test -v ./...`, each as its own command. " +
		"Report both outputs exactly. Change no files and make no commits."
	return modcache
}

// With the real CLI, a builder on the go preset runs go test on a scratch
// module with one dependency and succeeds offline.
func TestRealGoPresetRunsTestsOffline(t *testing.T) {
	l, spec := realFixture(t)
	goModule(t, &spec)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	if err := runner.Prefetch(t.Context(), spec.Preset, policy.Vars{Home: home, Run: spec.RunDir, Clone: spec.Clone, Cache: spec.Cache}, spec.Clone); err != nil {
		t.Fatal(shown("Prefetch: %v", err))
	}

	res, err := l.Launch(t.Context(), spec)
	report(t, spec, res, err)

	if err != nil {
		t.Fatal(shown("Launch: %v", err))
	}
	stream, rerr := os.ReadFile(res.StreamPath)
	if rerr != nil {
		t.Fatal(shown("%v", rerr))
	}
	out := string(stream)
	if !strings.Contains(out, "example.test/scratch") || strings.Contains(out, "FAIL") {
		t.Errorf("go test should pass offline with the dependency prefetched; see the stream in the run directory")
	}
	// The preset's variables must reach the builder's commands, whatever the
	// Chief's shell profile exports.
	if !strings.Contains(out, filepath.Join(spec.RunDir, "gocache")) {
		t.Error(shown("GOCACHE inside the session is not the run's own cache %s", filepath.Join(spec.RunDir, "gocache")))
	}
	// The scratch test logs os.TempDir(). It must be under the run's own
	// temp directory, which the launcher makes as sv-<random> in the
	// machine's /tmp, and not the directory every session of the user
	// shares, /tmp/claude-<uid>. The vendor follows CLAUDE_CODE_TMPDIR for
	// sandboxed commands only while its path is short.
	if !strings.Contains(out, "tempdir=/private/tmp/sv-") || strings.Contains(out, "tempdir=/tmp/claude-") {
		t.Errorf("TMPDIR inside the sandbox is not under the run's own temp directory; see tempdir= in the stream")
	}
	// A command that worked must report that it worked: when the vendor
	// cannot write its working-directory file, every command exits 1.
	if strings.Contains(out, "operation not permitted: /tmp/claude-") {
		t.Errorf("the vendor's shell could not write its working-directory file, so commands report failure; see the stream")
	}
}

// With the real CLI, the same run with the prefetch skipped fails inside the
// sandbox with a module-not-found error, not a hang.
func TestRealGoPresetWithoutPrefetchFailsFast(t *testing.T) {
	l, spec := realFixture(t)
	goModule(t, &spec)

	res, err := l.Launch(t.Context(), spec)
	report(t, spec, res, err)

	if err != nil {
		t.Fatal(shown("Launch: %v (a timeout here is the hang this test exists to catch)", err))
	}
	if res.Duration > 3*time.Minute {
		t.Error(shown("the run took %s; a missing module should fail at once", res.Duration.Round(time.Second)))
	}
	stream, rerr := os.ReadFile(res.StreamPath)
	if rerr != nil {
		t.Fatal(shown("%v", rerr))
	}
	out := string(stream)
	// go's own words, not the model's account of them. With the module cache
	// read-only and the proxy off, go tries to fetch the module, cannot write
	// into the cache, and stops with "[setup failed]"; on a cache it could
	// write it would say the lookup is disabled or the module cannot be
	// found. Any of the three is the fast failure this test is for.
	failed := false
	for _, own := range []string{"[setup failed]", "module lookup disabled by GOPROXY=off", "cannot find module"} {
		failed = failed || strings.Contains(out, own)
	}
	if !failed {
		t.Errorf("want go's own error for the missing module in the session's output; see the stream in the run directory")
	}
}

// With the real CLI, a session inside the sandbox runtime calls ticket_get
// through the bridge and gets its own ticket; its first message lists the
// saasy server and only its tools; the boundary check shows the calls folder
// writable and the answers folder not; after the run the call and the answer
// are in the bridge folders and the run token is in no file left in the run
// directory.
func TestRealBridgeTicketGet(t *testing.T) {
	l, spec := realFixture(t)
	// A records store of the scratch project, with no git: the broker writes
	// through the ticket service as `saasy run` will. It is in a folder of
	// the test's own, never under the run's root, which on an account's
	// folder is saasy's own.
	records := t.TempDir()
	ix, err := ticket.OpenIndex(filepath.Join(records, "index.db"))
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	defer ix.Close()
	svc := &ticket.Service{
		Project: "scratch", Prefix: "sv",
		Store: ticket.Store{Dir: filepath.Join(records, "projects", "scratch", "records")},
		Index: ix, Actor: "mayor", Machine: "test",
		Builders: []string{"scratch"},
	}
	if err := svc.Refresh(t.Context()); err != nil {
		t.Fatal(shown("%v", err))
	}
	const title = "Teach the kettle to whistle in F sharp"
	own, err := svc.Create(t.Context(), ticket.Ticket{To: "scratch", Title: title, Body: "The body of the ticket."})
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	spec.Ticket = own.ID
	spec.BridgeToken = runner.Secret("run-token-" + spec.RunID[:8])
	spec.Prompt = "Call the ticket_get tool with the id " + own.ID + " and report the ticket's exact title in your final message. " +
		"Do not read, write, or run anything else, and do not commit."

	folders, err := bridge.Prepare(spec.RunDir)
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	broker := bridge.New(bridge.Run{Project: "scratch", Builder: "scratch", Ticket: own.ID, RunID: spec.RunID, Token: spec.BridgeToken}, folders, svc)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	served := make(chan error, 1)
	go func() { served <- broker.Serve(ctx) }()

	res, err := l.Launch(t.Context(), spec)
	report(t, spec, res, err)
	stop()
	if err := <-served; err != nil {
		t.Error(shown("the broker: %v", err))
	}
	if err != nil {
		t.Fatal(shown("Launch: %v", err))
	}
	if res.Failed {
		t.Error(shown("the session failed: outcome %q, exit %d", res.Outcome, res.ExitStatus))
	}
	if !strings.Contains(res.Summary, title) {
		t.Error(shown("the final message does not carry the ticket's title, so ticket_get did not reach the session: %q", res.Summary))
	}
	// The launcher's own checks passed (the run was not stopped), so the first
	// message named the saasy server and no other; here the tools are read
	// back from the stream to see them.
	stream := readFile(t, res.StreamPath)
	if !strings.Contains(stream, "mcp__saasy__ticket_get") {
		t.Error("the session's tool list does not name the bridge's ticket_get")
	}
	calls, answers := 0, 0
	for _, dir := range []string{folders.Calls, folders.Answers} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(shown("%v", err))
		}
		for _, e := range entries {
			if bridge.ValidCallID(strings.TrimSuffix(e.Name(), ".json")) {
				if dir == folders.Calls {
					calls++
				} else {
					answers++
				}
			}
		}
	}
	if calls == 0 || answers != calls {
		t.Error(shown("want every call answered and kept: %d calls, %d answers", calls, answers))
	}
	// The run token is in the proxy's environment and in no file the run
	// left: not the call files, which stay as the record, and not the MCP
	// config, which is removed.
	token := spec.BridgeToken.Reveal()
	_ = filepath.WalkDir(spec.RunDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if raw, rerr := os.ReadFile(path); rerr == nil && strings.Contains(string(raw), token) {
			t.Error(shown("the run token is on disk in %s", path))
		}
		return nil
	})
	// The boundary check's own report is not kept; what is kept is that the
	// launch went on, which it does only when every probe held, the two
	// bridge probes included. A direct look: the answers folder is not in the
	// boundary's writable paths and the calls folder is.
	boundary := readFile(t, filepath.Join(spec.RunDir, sandboxFile))
	if !strings.Contains(boundary, `"`+folders.Calls+`"`) || strings.Contains(boundary, `"`+folders.Answers+`"`) {
		t.Error(shown("the boundary opens calls/ and not answers/:\n%s", boundary))
	}
}
