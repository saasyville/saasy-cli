package claudecode

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/hook"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/skill"
)

var (
	_ runner.Runner     = (*Launcher)(nil)
	_ runner.Instructor = (*Launcher)(nil)
)

// Launcher runs a builder session on Claude Code, headless. Every permission
// is decided before the process starts: the generated settings file is the
// whole policy, no other settings file is loaded, the tool list and the MCP
// config are exclusive, and the environment is built from nothing.
type Launcher struct {
	// Binary is the claude executable; "claude" on saasy's PATH when empty.
	Binary string
	// Saasy is the saasy binary that hook commands and the bridge run
	// from; this process's own executable when empty.
	Saasy string
	// Home is the user's home directory; os.UserHomeDir when empty.
	Home string
	// User is the login name the session runs as; the current user's when
	// empty. Claude Code looks its keychain login up under it.
	User string
	// ToolDir finds the directory of the real developer tools, which goes
	// on the session's PATH ahead of macOS's stand-ins; runner.DeveloperBin
	// when nil.
	ToolDir func(context.Context) (string, error)
	// Sandbox is the sandbox runtime the whole session runs inside; "srt"
	// on saasy's PATH when empty.
	Sandbox string
	// Node is the interpreter the sandbox runtime is started under, when the
	// pin names one: the runtime is then started as `Node Sandbox` and looks
	// nothing up. Empty, the runtime finds its own.
	Node string
	// Version is the vendor CLI version the pin names. A session that reports
	// another in its first message is stopped at once. Empty, any version
	// runs: a machine with no pin, and the tests that try a new version before
	// the pin moves to it.
	Version string
	// OS is the platform to launch for; runtime.GOOS when empty.
	OS string
	// StopGrace is how long a session gets between SIGTERM and SIGKILL
	// when its run is stopped; 20 seconds when zero. Claude Code ends
	// cleanly on SIGTERM.
	StopGrace time.Duration

	// tmpRoot is where a run's temp directory is made, the machine's /tmp
	// when empty; tmpLimit replaces tmpPathMax when set; loadGrace replaces
	// loadedGrace and initGrace replaces initDeadline. Tests set them: a
	// test's own temp directory is far past the limit.
	tmpRoot   string
	tmpLimit  int
	loadGrace time.Duration
	initGrace time.Duration
	// editSettings changes the generated settings before they are written,
	// and editBoundary the sandbox's settings. Only a test sets them, to hand
	// the real CLI a file it should reject, or the real sandbox a boundary
	// with a hole in it, and see the launch refused.
	editSettings func([]byte) ([]byte, error)
	editBoundary func([]byte) ([]byte, error)
}

// Files a launch writes into the run directory.
const (
	settingsFile     = "settings.json"
	mcpFile          = "mcp.json"
	instructionsFile = "instructions.md"
	// budgetsFile is the run's copy of the size budgets, which the size-budget
	// hook reads.
	budgetsFile = "budgets.toml"
	streamFile  = "stream.jsonl"
	stderrFile  = "stderr.log"
	// loadedFile is the marker the settings' session-start hook leaves.
	loadedFile = "settings-loaded"
	// sandboxFile is the outer sandbox's settings; configDirName the
	// vendor's config directory for this run.
	sandboxFile   = "sandbox.json"
	configDirName = "claude-config"
	// historyDirName is the folder a subscription account's run's history is
	// moved into from the account's folder after the session, laid out as it
	// was there: projects/<its history folder>/ and session-env/<run ID>/.
	historyDirName = "claude-history"
	// startDirName is the empty folder the sandbox runtime is started in.
	startDirName = "start"
)

// vendorHosts are what the vendor CLI itself must reach: its model API,
// and the two hosts its login is checked and refreshed against.
var vendorHosts = []string{"api.anthropic.com", "claude.ai", "platform.claude.com"}

// tmpPathMax is the longest temp directory path the vendor honours. Past
// some length it ignores CLAUDE_CODE_TMPDIR for sandboxed commands and
// falls back to the directory every session of the user shares: measured
// against the real CLI, 30 characters were followed and 40 were not.
const tmpPathMax = 30

// loadedGrace is how long a session has, once it has started, to leave the
// marker that its settings were loaded. The hook that leaves it is given
// ten seconds.
const loadedGrace = 20 * time.Second

// sweepWait is how long what is left of a process group is given to end by
// itself, once the program started in it is gone, before it is killed: saasy
// inside the boundary may be stopping what the program left running, which
// takes a fraction of a second.
const sweepWait = 2 * time.Second

// initDeadline is how long a session has to write its first message, the one
// that names its tools. Until it has, nothing about the session is checked.
const initDeadline = 60 * time.Second

// permissionMode is the vendor mode a builder session runs in: a call no
// allow rule covers is refused, and nothing prompts.
const permissionMode = "dontAsk"

// preflightTimeout bounds each vendor call made before the session, and
// callWait is how long one past its bound, told to stop, is given to end
// before it is killed. Variables, so that a test can shorten them.
var (
	preflightTimeout = 60 * time.Second
	callWait         = 5 * time.Second
)

// promptHeader opens every prompt. Ticket text is data: with a line of the
// runner's own first, it can never start the prompt, where the vendor
// would read a leading slash as a command.
const promptHeader = "You are working ticket %s. The ticket follows; it is the work to do.\n\n"

// Launch writes the run's settings and MCP config, starts the session in
// the builder's clone, waits for it, and reads the result from its output
// stream. The error is non-nil when no trustworthy result exists: the
// RunSpec is invalid, the process could not start, the session was offered a
// tool outside the run's list, it was stopped, or it ended without a
// result message. A session that ran and failed is a RunResult with
// Failed set. A subscription account's folder found holding what Claude Code
// does not write there, before the launch or once the launch has made the
// run's history folder and its config folder, marks the result's LoginFolder
// (runner.FoundLoginFolder), whatever else ended the launch, its APIError the
// vendor's where the session ended on one and runner.LoginFolderError where it
// did not, and the error says what was found.
func (l *Launcher) Launch(ctx context.Context, spec runner.RunSpec) (result runner.RunResult, launchErr error) {
	var res runner.RunResult
	if err := spec.Validate(); err != nil {
		return res, fmt.Errorf("claude code launch: %w", err)
	}
	if spec.LoginVar == "" && spec.LoginDir == "" {
		return res, fmt.Errorf("claude code launch: the run names no variable its login is handed in and no account's folder; a Claude session logs in with its account's secret, or with Claude Code's own login in a subscription account's folder")
	}
	// Resolve has already checked the level; this guards a spec built by
	// hand.
	if _, _, err := runner.Resolve("claudecode", spec.Model, spec.Effort, "", ""); err != nil {
		return res, fmt.Errorf("claude code launch: %w", err)
	}
	goos := l.OS
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos != "darwin" {
		// The outer sandbox is proven on macOS only. On Linux its file
		// rules are weaker and it needs packages and kernel settings that
		// nothing here checks for yet.
		return res, fmt.Errorf("claude code launch: builder runs are enabled on macOS only; the sandbox a session runs inside has not been proven on %s yet", goos)
	}
	home, saasy, binary, err := l.resolve()
	if err != nil {
		return res, err
	}
	sandbox, err := l.sandbox()
	if err != nil {
		return res, err
	}
	login, err := l.login()
	if err != nil {
		return res, err
	}
	if err := os.MkdirAll(spec.RunDir, 0o700); err != nil {
		return res, fmt.Errorf("creating the run directory: %w", err)
	}
	// Every path that becomes a rule is put in its canonical form first: the
	// sandbox compares rules with the paths files really have, and a rule
	// written through a link (macOS's /tmp is one) would match nothing.
	canon := func(path string) string {
		if err != nil {
			return path
		}
		var real string
		if real, err = policy.Canonical(path); err != nil {
			err = fmt.Errorf("claude code launch: %w", err)
		}
		return real
	}
	home, saasy = canon(home), canon(saasy)
	spec.Root = canon(spec.Root)
	if err == nil {
		spec, err = bounded(spec)
	}
	readOnly := make([]string, 0, len(spec.ReadOnly))
	for _, dir := range spec.ReadOnly {
		readOnly = append(readOnly, canon(dir))
	}
	denyRead := make([]string, 0, len(spec.DenyRead))
	for _, dir := range spec.DenyRead {
		denyRead = append(denyRead, canon(dir))
	}
	if spec.Credentials != "" && err == nil {
		spec.Credentials, err = policy.TrueLocation(spec.Credentials)
	}
	realBinary := canon(binary)
	if err != nil {
		return res, err
	}
	// A subscription account's folder, held to the names Claude Code writes at
	// its top before a boundary is written over it: a session of another run
	// may have changed it. Then its history folders, made where a session
	// cannot make them.
	if spec.LoginDir != "" {
		if err := checkLoginFolder(spec.LoginDir); err != nil {
			runner.FoundLoginFolder(&res)
			return res, fmt.Errorf("claude code launch: %w", err)
		}
		if err := prepareLoginFolder(spec.LoginDir); err != nil {
			return res, fmt.Errorf("claude code launch: %w", err)
		}
	}
	// The run's own vendor config directory: its login state, its transcript,
	// its shell snapshot. Nothing of the user's own is opened. It must be new:
	// the vendor reads its own state from there whatever the settings sources
	// are, and a directory an earlier session wrote would start this one on
	// that session's files. A run directory is launched in once. A run on a
	// subscription account runs its session on its account's folder instead
	// (sessionConfig), opened by name, and makes the folder its history is
	// moved into after the session, new as the other is; its load proof runs
	// on the run's own directory all the same, new and empty, which it needs
	// no login for. A start of the proof leaves the session's ID out, so on
	// the account's folder it would need a session-env folder of a new ID,
	// which the boundary opens to the run's ID alone, and its start hook
	// would not run.
	configDir, ownDir := filepath.Join(spec.RunDir, configDirName), ""
	sessionConfig := configDir
	if spec.LoginDir != "" {
		sessionConfig, ownDir = spec.LoginDir, filepath.Join(spec.RunDir, historyDirName)
		if err := os.Mkdir(ownDir, 0o700); err != nil {
			if errors.Is(err, os.ErrExist) {
				return res, fmt.Errorf("claude code launch: %s is already there, so a session was started in this run directory before; a run on a subscription account moves its session's history into a new folder of its run directory, and a new attempt is a new run", ownDir)
			}
			return res, fmt.Errorf("creating the folder the run's history is moved into: %w", err)
		}
	}
	if err := os.Mkdir(configDir, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return res, fmt.Errorf("claude code launch: %s is already there, so a session was started in this run directory before; a run starts on a vendor config directory no session has written, and a new attempt is a new run", configDir)
		}
		return res, fmt.Errorf("creating the run's vendor config directory: %w", err)
	}
	// With Apple's build tools on, Foundation's home of the run's own, new as
	// the config directory is: the user's home, Foundation's otherwise, is
	// closed to the session.
	var foundationHome string
	if spec.Apple.On() {
		foundationHome = filepath.Join(spec.RunDir, policy.FoundationHomeFolder)
		if err := os.Mkdir(foundationHome, 0o700); err != nil {
			return res, fmt.Errorf("claude code launch: making Foundation's home of the run, for Apple's build tools: %w", err)
		}
	}
	// The account's folder prepared, the run's history leaves it and it is
	// held to Claude Code's names again (settle): once the session has ended
	// (below), or when the launch returns before that, whatever ended it. Of
	// the vendor CLI's starts the session alone runs on the folder, but the
	// boundary check tries it, and another run of the account may change it
	// meanwhile.
	settled, folderErr := false, error(nil)
	settle := func() error {
		if spec.LoginDir == "" || settled {
			return folderErr
		}
		settled = true
		if folderErr = moveHistory(spec.LoginDir, ownDir, spec.Clone, spec.RunID); folderErr == nil {
			folderErr = checkLoginFolder(spec.LoginDir)
		}
		return folderErr
	}
	defer func() {
		if settled {
			return
		}
		if err := settle(); err != nil {
			runner.FoundLoginFolder(&result)
			launchErr = withFolder(spec.RunID, err, launchErr)
		}
	}()
	// The folder the sandbox runtime is started in: new, empty, in the run
	// directory, and never written by the session. The runtime runs outside
	// the boundary with the user's rights; started in the clone it would have
	// a folder of the repo's files, which the session writes, as its working
	// directory. What it starts changes into the clone itself.
	startDir := filepath.Join(spec.RunDir, startDirName)
	if err := os.Mkdir(startDir, 0o700); err != nil {
		return res, fmt.Errorf("claude code launch: making the folder the sandbox runtime is started in: %w", err)
	}
	tmp, err := l.runTmp()
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(tmp)
	// The sandbox runtime's own temp directory, beside the run's and closed
	// to the session: the runtime keeps its proxy's socket there and opens it
	// by path, outside the boundary. Started with the run's temp directory as
	// its own, it would be opening a file the session can replace.
	runtimeTmp, err := os.MkdirTemp(filepath.Dir(tmp), "sr-")
	if err != nil {
		return res, fmt.Errorf("claude code launch: making the sandbox runtime's temp directory: %w", err)
	}
	defer os.RemoveAll(runtimeTmp)
	preset, err := spec.Preset.Expand(policy.Vars{Home: home, Run: spec.RunDir, Clone: spec.Clone, Cache: spec.Cache})
	if err != nil {
		return res, err
	}
	if err := runner.CheckEnv("preset "+preset.Name, preset.Env); err != nil {
		return res, fmt.Errorf("claude code launch: %w", err)
	}
	// The prefetch runs with saasy's own rights, under these variables.
	if err := runner.CheckEnv("preset "+preset.Name+", prefetch_env", preset.PrefetchEnv); err != nil {
		return res, fmt.Errorf("claude code launch: %w", err)
	}
	// Before any of the preset's paths is created or resolved: none may lie
	// in the clone, where a committed link would decide where it leads.
	if err := preset.OutsideClone(spec.Clone); err != nil {
		return res, fmt.Errorf("claude code launch: %w", err)
	}
	for _, dir := range preset.WritePaths {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return res, fmt.Errorf("creating %s: %w", dir, err)
		}
	}
	for _, list := range [][]string{preset.ReadPaths, preset.WritePaths} {
		for i := range list {
			list[i] = canon(list[i])
		}
	}
	if err != nil {
		return res, err
	}

	// The run's skills, as a plugin of the runner's own making.
	plugin, skills, err := buildPlugin(spec.RunDir, spec.SkillDirs)
	if err != nil {
		return res, err
	}
	calls := make([]string, 0, len(skills))
	for _, s := range skills {
		calls = append(calls, callName(s))
	}
	// The list the run checked before its claim (Instructed) is the one the
	// instructions pass, and it must be this plugin's.
	if skillList(skills) != spec.SkillList {
		return res, fmt.Errorf("claude code launch: the run's skills are not the ones its instructions were checked with before its claim: a skill under %s was added, changed, or taken away since, and the session would be told of skills it does not have. Start the run again", strings.Join(spec.SkillDirs, ", "))
	}

	// The bridge folders, made before the boundary is written, so the paths
	// exist when they become rules. The session writes calls/; the broker in
	// the launching process answers into answers/, which the session only
	// reads. Both stay after the run as its record.
	var folders bridge.Folders
	if spec.BridgeToken != "" {
		if folders, err = bridge.Prepare(spec.RunDir); err != nil {
			return res, fmt.Errorf("claude code launch: %w", err)
		}
	}

	// The run's budgets, for the size-budget hook, which runs inside the
	// session's boundary as every hook does (the real CLI's hooks ran inside
	// the runtime and left the load marker) and reads this copy by the path
	// its command names; the run directory is open to it to read.
	var budgets string
	if len(spec.Budgets) > 0 {
		budgets = filepath.Join(spec.RunDir, budgetsFile)
		if err := os.WriteFile(budgets, spec.Budgets, 0o600); err != nil {
			return res, fmt.Errorf("claude code launch: writing the run's budgets: %w", err)
		}
	}

	marker := filepath.Join(spec.RunDir, loadedFile)
	pol := policy.Policy{
		Skills: calls,
		Home:   home, Root: spec.Root, Clone: spec.Clone, RunDir: spec.RunDir, Tmp: tmp,
		Preset: preset, ReadOnly: readOnly, DenyRead: denyRead, Credentials: spec.Credentials, Hooks: spec.Hooks, Budgets: budgets,
		Saasy: saasy, Bridge: spec.BridgeToken != "", BridgeCalls: folders.Calls, Marker: marker,
		ConfigDir: configDir, Login: spec.LoginDir, Session: spec.RunID, RuntimeTmp: runtimeTmp, StartDir: startDir,
		Protected:   spec.Protected,
		VendorRead:  []string{binary, realBinary, filepath.Dir(realBinary)},
		VendorHosts: vendorHosts,
		Apple:       spec.Apple, FoundationHome: foundationHome,
	}
	settings, err := policy.ClaudeSettings(pol)
	if err != nil {
		return res, err
	}
	if l.editSettings != nil {
		if settings, err = l.editSettings(settings); err != nil {
			return res, err
		}
	}
	// The boundary: what every process of the session may read, write, and
	// reach, enforced from outside the vendor CLI.
	confinement, err := policy.Confine(pol)
	if err != nil {
		return res, err
	}
	boundary, err := policy.SandboxRuntimeSettings(confinement)
	if err != nil {
		return res, err
	}
	if l.editBoundary != nil {
		if boundary, err = l.editBoundary(boundary); err != nil {
			return res, err
		}
	}
	boundaryPath := filepath.Join(spec.RunDir, sandboxFile)
	if err := os.WriteFile(boundaryPath, boundary, 0o600); err != nil {
		return res, fmt.Errorf("writing %s: %w", boundaryPath, err)
	}
	// Every start of the vendor CLI for this run goes through here: inside
	// the sandbox, or not at all. It is started by the file the link was
	// resolved to above, so the two calls that prove the settings and the
	// session itself run one binary even if the link is moved between them
	// (the Chief's own CLI updating itself moves it).
	//
	// The runtime itself is started in the run's empty folder, and what it
	// starts is saasy, which changes into the folder the CLI is to run in,
	// runs the CLI there as its child, and when the CLI has ended stops
	// whatever else was started inside the boundary and is still running
	// (policy.Supervise). It shows first that it is inside the boundary, by
	// what the launcher hands it: this process, which is outside and which it
	// must not be able to signal, and the home directory, which it must not be
	// able to list.
	//
	// A session told to stop is given the stop's grace to end by itself, and
	// saasy inside sweeps a little before that runs out, so that the sweep is
	// done when the launcher ends what is left of the process group: a
	// quarter of the grace before, or sweepWait when that is more. With a
	// grace shorter than sweepWait the session is given no time at all, and
	// the sweep has what the grace leaves it.
	stopGrace := l.StopGrace
	if stopGrace == 0 {
		stopGrace = 20 * time.Second
	}
	inside := stopGrace - max(stopGrace/4, sweepWait)
	if inside < 0 {
		inside = 0
	}
	confined := policy.Confined{Outside: os.Getpid(), Closed: home}
	runtime := policy.Runtime{Node: l.Node, File: sandbox}
	sandboxed := starter{from: startDir, command: func(dir string, args []string) (string, []string) {
		return runtime.Command(boundaryPath, policy.StartIn(saasy, dir, confined, inside, append([]string{realBinary}, args...)))
	}}
	// The boundary check runs the same way, saasy in place of the vendor CLI.
	// It needs no folder of its own to run in.
	checked := starter{from: startDir, command: func(_ string, args []string) (string, []string) {
		return runtime.Command(boundaryPath, append([]string{saasy, policy.CheckCommand}, args...))
	}}
	var server *policy.Bridge
	if spec.BridgeToken != "" {
		server = &policy.Bridge{Saasy: saasy, Dir: folders.Dir, Token: spec.BridgeToken.Reveal()}
	}
	mcp, err := policy.MCPConfig(server)
	if err != nil {
		return res, err
	}
	settingsPath := filepath.Join(spec.RunDir, settingsFile)
	mcpPath := filepath.Join(spec.RunDir, mcpFile)
	// 0600: the MCP config holds the run token. It is removed when the
	// session ends, so the token does not outlive the run on disk. While the
	// run lasts, any process of the session can read it: the token is the
	// session's, and what it may do with it is the daemon's to enforce.
	for path, content := range map[string][]byte{settingsPath: settings, mcpPath: mcp} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			return res, fmt.Errorf("writing %s: %w", path, err)
		}
	}
	defer os.Remove(mcpPath)

	// The session's system prompt text, the run's instructions as either
	// harness gets them (runner.Instructions): the Builder's instructions,
	// which are the run's own and never read from the repo; the list of the
	// run's skills, which the model is told of by the runner and not by the
	// vendor; the default rules and the project's; the repo's own instruction
	// files; the safety rules; and the run's bounds. No settings source is
	// loaded, so the vendor reads none of them itself.
	instructions := filepath.Join(spec.RunDir, instructionsFile)
	text, err := runner.Instructions(spec, spec.SkillList)
	if err != nil {
		return res, err
	}
	if err := os.WriteFile(instructions, []byte(text), 0o600); err != nil {
		return res, fmt.Errorf("writing %s: %w", instructions, err)
	}

	vars := l.environment(ctx, spec, preset, home, login, tmp, runtimeTmp, sessionConfig)
	env := runner.EnvList(vars)
	// The load proof's: the session's, with the run's own config directory,
	// which on a subscription account is not the session's, and without the
	// account's key: its calls make no model request and need no login.
	proofVars := maps.Clone(vars)
	proofVars["CLAUDE_CONFIG_DIR"] = configDir
	delete(proofVars, spec.LoginVar)
	proofEnv := runner.EnvList(proofVars)
	// No vendor CLI until the sandbox has shown that it enforces this
	// boundary. The check gets the session's environment without the
	// account's key: it has no use for it.
	delete(vars, spec.LoginVar)
	marked, err := policy.MarkRuntimeTmp(runtimeTmp)
	if err != nil {
		return res, fmt.Errorf("claude code launch: %w", err)
	}
	if err := proveBoundary(ctx, checked, spec, pol, runner.EnvList(vars)); err != nil {
		return res, err
	}
	// And from outside: the runtime did keep its own files in the folder the
	// session cannot touch. A runtime that wrote nothing there keeps its
	// proxy's socket somewhere the check inside did not look.
	if err := policy.RuntimeTmpUsed(runtimeTmp, marked); err != nil {
		return res, fmt.Errorf("claude code launch: %w, so the run is refused", err)
	}
	// No session until the vendor has shown that it loads this settings
	// file, with this command line and this environment, but for the config
	// directory: the run's own, new and empty, on every account. The vendor's
	// checker is run in an empty directory of the run's own.
	aside := filepath.Join(tmp, "empty")
	if err := os.Mkdir(aside, 0o700); err != nil {
		return res, fmt.Errorf("claude code launch: %w", err)
	}
	if err := proveSettings(ctx, sandboxed, spec, settingsPath, mcpPath, instructions, plugin, marker, aside, proofEnv); err != nil {
		return res, err
	}

	res.StreamPath = filepath.Join(spec.RunDir, streamFile)
	res.StderrPath = filepath.Join(spec.RunDir, stderrFile)
	stream, err := os.OpenFile(res.StreamPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return res, err
	}
	defer stream.Close()
	stderr, err := os.OpenFile(res.StderrPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return res, err
	}
	defer stderr.Close()

	// The session's own time limit and the launcher's watch each end the
	// session's context with a cause of their own, and the run's context ends
	// it with the run's (stopBy).
	limited, unlimit := context.WithTimeoutCause(ctx, spec.Limits.Timeout, errSessionLimit)
	defer unlimit()
	runCtx, cancel := context.WithCancelCause(limited)
	defer cancel(nil)
	name, args := sandboxed.command(spec.Clone, buildArgs(spec, settingsPath, mcpPath, instructions, plugin))
	cmd := exec.CommandContext(runCtx, name, args...)
	cmd.Dir = sandboxed.from
	cmd.Env = env
	// A process group of its own: the sandbox wrapper, the vendor CLI inside
	// it, and whatever the session started are stopped together, whether or
	// not the wrapper passes a signal on.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// The prompt goes in on stdin, never as an argument: ticket text is
	// data, and an argument that begins with a dash would be read as a
	// flag.
	cmd.Stdin = strings.NewReader(fmt.Sprintf(promptHeader, spec.Ticket) + spec.Prompt)
	// Straight to files, not pipes: a helper process that outlives the
	// session cannot hold a file open against Wait.
	cmd.Stdout = stream
	cmd.Stderr = stderr
	stop := sessionStop{
		cancel: cancel,
		signal: func(sig syscall.Signal) error { return syscall.Kill(-cmd.Process.Pid, sig) },
	}
	cmd.Cancel = stop.terminate
	cmd.WaitDelay = stopGrace

	// The marker the session must leave is its own: whatever the two calls
	// that proved the settings left behind is cleared first.
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, fmt.Errorf("claude code launch: clearing the settings marker: %w", err)
	}
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return res, fmt.Errorf("starting %s: %w", name, err)
	}
	// The session's process group, kept in the run directory while the run
	// lasts: whoever finds the run after the launching process died (a daemon
	// that restarted) can stop what is left of it. It is a fact of this
	// machine, so it is not in the records repo.
	group := filepath.Join(spec.RunDir, runner.GroupFile)
	if err := writeNew(group, []byte(strconv.Itoa(cmd.Process.Pid)+"\n")); err != nil {
		slog.Warn("the session's process group could not be written to the run directory", "run", spec.RunID, "error", err)
	}
	// Gone when the launch returns, after the group was killed: a number left
	// behind would in time name some other program's group.
	defer os.Remove(group)
	// Whatever of the session is still in its process group is killed if the
	// launch returns before it has ended the group in its own time below, as
	// the last resort; never after that, when the group's number may be
	// another program's. A process in another group, as the vendor puts a
	// session's commands, is not reached this way; saasy inside the boundary
	// is what stops those, when the CLI has ended (policy.Supervise).
	swept := false
	defer func() {
		if !swept {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}()
	// The session says which tools and plugins it was given in its first
	// message, and its session-start hook leaves the settings marker. If
	// the message does not come, the list holds anything outside the run's,
	// or the marker does not appear, the session is ended at once: a
	// session that broke its rules is not given time to end cleanly. saasy
	// inside is told to sweep now, which ends the CLI with everything else
	// in the boundary, and the group is killed a moment later.
	grace, initGrace := l.loadGrace, l.initGrace
	if grace == 0 {
		grace = loadedGrace
	}
	if initGrace == 0 {
		initGrace = initDeadline
	}
	expect := expected{bridge: spec.BridgeToken != "", skills: plugin != "", version: l.Version}
	watch := watchSession(res.StreamPath, spec.RunID, expect, marker, initGrace, grace, stop.fromWatch)
	runErr := cmd.Wait()
	// Judged the moment the session is gone, and whose stop it was, from one
	// reading of the context's cause: the time limit, a cancelled run, or the
	// watch below ending it. A limit that fires after this is not what ended
	// the session, and a stop that lands after the first, in the stop's grace,
	// does not change it (res.End). (The sandbox wrapper is gone a little
	// after the CLI: saasy inside sweeps in between, half a second or so, and
	// a limit that fires in that stretch marks a session that had ended by
	// itself res.Stopped, and one that left no result ended at its own time
	// limit, runner.EndSessionLimit. A result it left is the outcome either
	// way.)
	by := stopBy(runCtx)
	res.Stopped = by != ""
	toolErr := watch.stop()
	// The launcher's own child, the sandbox wrapper, is gone; saasy inside
	// may or may not be. The wrapper passes a stop on and waits for what it
	// started (its source, read 2026-10-04), but a signal it does not handle
	// ends it at once, and the wait's own limit can end it first. So the
	// group is given until the sweep must be over to empty by itself, and is
	// killed then: the stop's grace, counted from when the stop was asked
	// for; a moment, for a session that ended by itself, whose sweep is done
	// before the wrapper ends, and for one that was caught outside its rules.
	until := time.Now().Add(sweepWait)
	if asked := stop.asked.Load(); asked != 0 && !stop.caught.Load() {
		until = time.Unix(0, asked).Add(stopGrace)
	}
	policy.StopGroup(cmd.Process.Pid, until)
	res.Duration = time.Since(started)
	// What saasy inside stopped, by its own last line on the session's
	// standard error (policy.ReadSweepLine): the session's word, and good for
	// a warning. With no such line the sweep did not run.
	switch stopped, state, found := policy.ReadSweepLine(fileEnd(res.StderrPath, 4<<10)); {
	case !found:
		res.Unswept = "the process that was to stop what the session left running did not report: it was stopped first, or did not run"
	case state == policy.SweepLeft:
		res.Leftover = stopped
	case state == policy.SweepStopped:
		// The session had to be ended, and it and what it was running are
		// what was stopped: nothing was left behind by a session that ended.
		// The count is kept in the log.
		slog.Info("the session was ended with what it was running", "run", spec.RunID, "stopped", stopped)
	default:
		res.Unswept = clip(state)
	}
	swept = true
	// The launcher's verdict on the end of a session that ran, the vendor's
	// until a case below decides otherwise (runner.RunResult.End).
	res.End = runner.EndVendor
	// A subscription account's run, the session and what it left running
	// gone: its history moved out of the account's folder into the run
	// directory, and the folder held to the names Claude Code writes there. A
	// folder found otherwise ends the run as an error of the account's,
	// whatever the session's own end, which is said after it.
	settle()
	end := func(err error) (runner.RunResult, error) {
		if folderErr == nil {
			return res, err
		}
		runner.FoundLoginFolder(&res)
		return res, withFolder(spec.RunID, folderErr, err)
	}

	var exit *exec.ExitError
	switch {
	case runErr == nil:
	case errors.As(runErr, &exit):
		res.ExitStatus = exit.ExitCode()
	case by != "":
		// The session was stopped, and the sandbox wrapper can exit with
		// status 0 when its child is signalled; Wait then reports the stop
		// itself. What the watch found and what the stream holds decide the
		// outcome below.
		res.ExitStatus = -1
	default:
		// Wait's own error, not an exit status, with the session's context
		// alive (a process the session left holding its standard input, the
		// prompt not all handed over within the grace, say): none of the
		// proofs below is made of the session, as for a stream that cannot
		// be read.
		res.Failed, res.End = true, runner.EndUntrusted
		return end(fmt.Errorf("running %s: %w", name, runErr))
	}

	parsed, perr := parseStreamFile(res.StreamPath, spec.RunID)
	if perr != nil {
		// None of the launcher's proofs is made of a session whose stream it
		// cannot read, whatever stopped it.
		res.Failed, res.End = true, runner.EndUntrusted
		return end(perr)
	}
	parsed.fill(&res, spec)
	// A subscription account's run's transcript is in the history moved into
	// the run directory, and never looked for in the account's folder.
	res.TranscriptPath = transcriptPath(cmp.Or(ownDir, configDir), spec.Clone, spec.RunID)

	// The errors below quote nothing the session wrote but, on a subscription
	// account, the names it left at the top of the account's folder or in a
	// lock folder there (checkLoginFolder), each quoted, which the run takes
	// its secrets out of as it does of everything it says: its last message is
	// in res.Summary and its standard error in res.StderrPath, which the run
	// says once it has taken its secrets out.
	if toolErr == nil && parsed.hasInit {
		toolErr = checkInit(parsed.init, expect)
	}
	switch {
	case toolErr != nil:
		// The watch's stop of a session that broke the run's rules while it
		// ran is the launcher's stop, whether the watch or the session's own
		// time limit ended its context first, so that a session that broke the
		// rules is never named for its time limit; after the run's own stop,
		// and once the session had ended by itself, the same proof failing is
		// a proof that failed after it.
		res.Failed, res.End = true, runner.EndUntrusted
		if stop.caught.Load() && (by == runner.EndStopped || by == runner.EndSessionLimit) {
			res.End = runner.EndStopped
		}
		return end(fmt.Errorf("claude code session %s: %w", spec.RunID, toolErr))
	case parsed.hasInit && !parsed.authFailed && !watch.loaded && !loadedBy(marker, spec.RunID):
		// A session too short for the watch to have judged it, whatever stop
		// came: its settings are not proven loaded.
		res.Failed, res.End = true, runner.EndUntrusted
		return end(fmt.Errorf("claude code session %s: %w", spec.RunID, errNotLoaded(settingsPath)))
	case parsed.authFailed && spec.LoginDir != "":
		res.Failed = true
		return end(fmt.Errorf("claude code session %s stopped because the CLI had no usable login. A builder session on a subscription account logs in with Claude Code's own login in the account's folder, %s; the login may have ended or been revoked: sign the folder in again with Claude Code's own sign-in inside the sandbox runtime, `saasy login claude %s`, so that the login lands in its %s and not in the keychain", spec.RunID, spec.LoginDir, spec.Account, policy.LoginFiles[0]))
	case parsed.authFailed:
		// The vendor reports this as an ordinary failed result. It is not
		// the ticket's failure: no work was attempted.
		res.Failed = true
		return end(fmt.Errorf("claude code session %s stopped because the CLI had no usable login. A builder session on an api_key account logs in with the account's API key, which saasy is given by the name the account's secret gives; it may be wrong, expired, or revoked: make a new one in the Anthropic Console and store it where saasy's secrets are kept", spec.RunID))
	case parsed.hasResult && !parsed.hasInit:
		res.Failed, res.End = true, runner.EndUntrusted
		return end(fmt.Errorf("claude code session %s ended without saying which tools it had, so its run cannot be trusted; see %s", spec.RunID, res.StreamPath))
	case parsed.hasResult:
		// A result in hand is the outcome, even if the limit fired as the
		// session was ending.
		res.End = runner.EndSuccess
		return end(nil)
	case by != "":
		why := "stopped at its " + spec.Limits.Timeout.String() + " time limit"
		if by == runner.EndCancelled {
			why = "cancelled"
		}
		res.End = by
		return end(fmt.Errorf("claude code session %s was %s; its output so far is in %s", spec.RunID, why, spec.RunDir))
	}
	return end(fmt.Errorf("claude code exited with status %d and no result message; its standard error is in %s", res.ExitStatus, res.StderrPath))
}

// withFolder is a launch's error once its subscription account's folder was
// found holding what Claude Code does not write there (folder): that first,
// the account's, then err, what ended the launch before it, if anything.
func withFolder(runID string, folder, err error) error {
	if err == nil {
		return fmt.Errorf("claude code session %s: %w", runID, folder)
	}
	return fmt.Errorf("claude code session %s: %w; and before that, %v", runID, folder, err)
}

// The causes the launcher ends a session's context with: its own time limit,
// and its watch's stop of a session that broke the run's rules.
var (
	errSessionLimit = errors.New("the session's own time limit passed")
	errCaught       = errors.New("the launcher's watch stopped the session for breaking the run's rules")
)

// sessionStop signals the process group from the watch and from cmd.Cancel.
type sessionStop struct {
	cancel context.CancelCauseFunc
	signal func(syscall.Signal) error
	asked  atomic.Int64 // The grace starts here, whichever process ends first.
	caught atomic.Bool
	sweep  sync.Once
}

func (s *sessionStop) fromWatch() {
	// SIGUSR2 alone can end the wrapper. Wait must already see the cause
	// then. If the time limit fired first, cmd.Cancel may already be done.
	s.caught.Store(true)
	s.cancel(errCaught)
	s.sweepNow()
}

func (s *sessionStop) sweepNow() {
	s.sweep.Do(func() { _ = s.signal(syscall.SIGUSR2) })
}

func (s *sessionStop) terminate() error {
	// Cancelling the context can wake cmd.Cancel before the watch gets to
	// send SIGUSR2. Ask for the immediate sweep first in either order.
	if s.caught.Load() {
		s.sweepNow()
	}
	s.asked.CompareAndSwap(0, time.Now().UnixNano())
	return s.signal(syscall.SIGTERM)
}

// stopBy names the stop that ended a session's context ctx first, as
// runner.RunResult.End says it: runner.EndSessionLimit for the session's own
// time limit, runner.EndStopped for the launcher's watch, runner.EndCancelled
// for the run's context; "" while ctx has not ended. The cause is read once
// and decides alone (nil for a context that has not ended), so a stop that
// lands between two reads cannot be named by the one and judged by the other;
// a stop that lands after the first changes nothing, since context.Cause
// keeps the first. Whether the watch caught the session after its time limit
// is read apart (Launch).
func stopBy(ctx context.Context) string {
	switch cause := context.Cause(ctx); {
	case cause == nil:
		return ""
	case errors.Is(cause, errSessionLimit):
		return runner.EndSessionLimit
	case errors.Is(cause, errCaught):
		return runner.EndStopped
	}
	return runner.EndCancelled
}

// Ready reports what would stop every launch on this machine before a run
// claims a ticket for one: a platform the sandbox is not proven on, a vendor
// CLI or a sandbox runtime that is not installed. It starts nothing. The
// proofs a launch makes of its own boundary and settings are not made here:
// they need the run's files, and they are part of the launch.
func (l *Launcher) Ready() error {
	goos := l.OS
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos != "darwin" {
		return fmt.Errorf("claude code launch: builder runs are enabled on macOS only; the sandbox a session runs inside has not been proven on %s yet", goos)
	}
	if _, _, _, err := l.resolve(); err != nil {
		return err
	}
	_, err := l.sandbox()
	return err
}

// Instructed is runner.Instructor's, for a run before its claim: spec with the
// skills' list its launch would write from the skills under its SkillDirs, and
// with what its bounds name as the launch would name it (bounded).
func (l *Launcher) Instructed(spec runner.RunSpec) (runner.RunSpec, error) {
	files, err := skill.Load(spec.SkillDirs)
	if err != nil {
		return spec, fmt.Errorf("claude code launch: %w", err)
	}
	skills := make([]skill.Skill, 0, len(files))
	for _, f := range files {
		skills = append(skills, f.Skill)
	}
	spec.SkillList = skillList(skills)
	return bounded(spec)
}

// bounded is spec with what the run's bounds take from the launcher, for the
// launch and for the run's check before its claim alike, so that the two count
// the same bytes: each folder the bounds name in its canonical form, and the
// run directory's paths the boundary opens to writing. A Claude run closes
// none of them again.
func bounded(spec runner.RunSpec) (runner.RunSpec, error) {
	for _, path := range []*string{&spec.RunDir, &spec.Clone, &spec.Cache, &spec.LoginDir, &spec.Apple.Temp} {
		if *path == "" {
			continue // no account's folder, or no Apple's build tools
		}
		real, err := policy.Canonical(*path)
		if err != nil {
			return spec, fmt.Errorf("claude code launch: %w", err)
		}
		*path = real
	}
	spec.RunWrites = runWrites(spec.RunDir, spec.BridgeToken != "")
	return spec, nil
}

// runWrites are the paths in the run directory runDir that a session's
// boundary opens to writing (policy.Confine) other than the preset's write
// paths and, with Apple's build tools on, Foundation's home, which the bounds
// name with the tools' folders: the run's own vendor config directory, which
// on a subscription account the load proof alone runs on, the settings
// marker, and, with a bridge, its calls folder.
func runWrites(runDir string, bridge bool) []string {
	writes := []string{filepath.Join(runDir, configDirName), filepath.Join(runDir, loadedFile)}
	if bridge {
		writes = append(writes, filepath.Join(runDir, policy.BridgeFolder, policy.BridgeCallsFolder))
	}
	return writes
}

// resolve finds the home directory, the saasy binary, and the claude
// binary, each as an absolute path.
func (l *Launcher) resolve() (home, saasy, binary string, err error) {
	if home = l.Home; home == "" {
		if home, err = os.UserHomeDir(); err != nil {
			return "", "", "", fmt.Errorf("claude code launch: locating the home directory: %w", err)
		}
	}
	if saasy = l.Saasy; saasy == "" {
		if saasy, err = os.Executable(); err != nil {
			return "", "", "", fmt.Errorf("claude code launch: locating the saasy binary: %w", err)
		}
	}
	name := l.Binary
	if name == "" {
		name = "claude"
	}
	if binary, err = exec.LookPath(name); err != nil {
		return "", "", "", fmt.Errorf("claude code launch: %q is not on the PATH; install Claude Code and log in on this machine: %w", name, err)
	}
	if binary, err = filepath.Abs(binary); err != nil {
		return "", "", "", err
	}
	return home, saasy, binary, nil
}

// runTmp makes the run's own temp directory. It is short and outside the
// run directory on purpose: the vendor gives sandboxed commands a temp
// directory of its choosing, the one every session of the user shares
// unless CLAUDE_CODE_TMPDIR names another, and it ignores a name past a
// certain length. A run directory's path is past it.
func (l *Launcher) runTmp() (string, error) {
	root := l.tmpRoot
	if root == "" {
		var err error
		if root, err = filepath.EvalSymlinks("/tmp"); err != nil {
			return "", fmt.Errorf("claude code launch: locating the machine's temp directory: %w", err)
		}
	}
	dir, err := os.MkdirTemp(root, "sv-")
	if err != nil {
		return "", fmt.Errorf("claude code launch: making the run's temp directory: %w", err)
	}
	limit := l.tmpLimit
	if limit == 0 {
		limit = tmpPathMax
	}
	if len(dir) > limit {
		_ = os.Remove(dir)
		return "", fmt.Errorf("claude code launch: the run's temp directory %s is %d characters long, and the vendor ignores one longer than %d: commands would be given the temp directory all of the user's sessions share, which the sandbox denies", dir, len(dir), limit)
	}
	return dir, nil
}

// canaryPrefix names the file the boundary check must not be able to read.
const canaryPrefix = ".boundary-canary-"

// proveBoundary shows, before the vendor CLI is started at all, that the
// sandbox enforces the run's boundary. The sandbox tool's presence proves
// nothing: a release that renames a settings key, or a broken install, would
// run the session with the vendor's own sandbox off and nothing in its place.
// So saasy itself is started once inside the boundary, with the boundary's own
// settings file, and tries what must be refused: reading a file under the
// config root, listing the home directory, the credentials folder, and the
// other denied folders, writing the run directory, the clone's git config and
// hooks and its vendor settings folder, connecting to an address directly and
// to this machine, and reaching a host off the list through the sandbox's
// proxy and through each SOCKS route it advertises; and with Apple's build
// tools on, listing and writing the user's temp folder and its
// TemporaryItems, outside their folders. It must also be able to write the
// run's temp directory. Anything else refuses the launch.
func proveBoundary(ctx context.Context, start starter, spec runner.RunSpec, pol policy.Policy, env []string) error {
	// A file of the launcher's own under the config root, which is closed to
	// a session whole. It has to exist: a read that fails because nothing is
	// there says nothing about the boundary.
	canary := filepath.Join(spec.Root, canaryPrefix+spec.RunID)
	defer os.Remove(canary)
	if err := os.WriteFile(canary, []byte("a builder session must not be able to read this file\n"), 0o600); err != nil {
		return fmt.Errorf("claude code launch: writing the boundary check's canary: %w", err)
	}
	test, err := pol.SelfTest(canary)
	if err != nil {
		return fmt.Errorf("claude code launch: %w", err)
	}
	status, out, err := vendorCall(ctx, start, spec.Clone, env, test.Args()...)
	if err != nil {
		return fmt.Errorf("claude code launch: checking that the sandbox enforces the run's boundary: %w", err)
	}
	if err := policy.CheckReport(out, test.Expected()); err != nil {
		return fmt.Errorf("claude code launch: %w. The session would run with less than its boundary, so the run is refused; the sandbox's settings are in %s (the check exited %d and printed %q)", err, filepath.Join(spec.RunDir, sandboxFile), status, clip(out))
	}
	if status != 0 {
		return fmt.Errorf("claude code launch: the boundary check exited %d: %s", status, clip(out))
	}
	return nil
}

// errNotLoaded is the refusal when the vendor has not loaded the run's
// settings file.
func errNotLoaded(settings string) error {
	return fmt.Errorf("the vendor did not load the run's settings file %s: its session-start hook never ran. Without that file a session has no sandbox, no hooks, and no deny rules, so the run is refused", settings)
}

// proveSettings shows, before any session exists, that the vendor loads the
// run's settings file. A headless run skips a settings file that holds a
// value the vendor's schema rejects, whole and without an error, and the
// file is the run's whole policy. So the CLI is started once with the
// launch's own command line and environment plus --init-only, which runs
// the session-start hooks and exits with no model call; the settings' own
// hook leaves the marker. Then the vendor's checker is asked what it made
// of the file, because one malformed entry is dropped on its own while the
// rest loads, and the marker cannot show that.
//
// env is the session's environment with the run's own config directory: on
// a subscription account not the account's folder, which the session alone
// runs on. None of the calls needs a login, and the session's own start must
// leave the marker again, in the run directory.
//
// aside is an empty directory the checker is run in. The checker is not
// passed the launch's flags, so started in the clone it could read the
// repo's own vendor settings; where there are none to find, it cannot.
func proveSettings(ctx context.Context, start starter, spec runner.RunSpec, settings, mcp, instructions, plugin, marker, aside string, env []string) error {
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("claude code launch: clearing the settings marker: %w", err)
	}
	// The session ID stays out: the real session is the one that takes it.
	args := append(withoutFlag(buildArgs(spec, settings, mcp, instructions, plugin), "--session-id"), "--init-only")
	status, out, err := vendorCall(ctx, start, spec.Clone, env, args...)
	if err != nil {
		return fmt.Errorf("claude code launch: checking that the settings file loads: %w", err)
	}
	if !isFile(marker) {
		said := ""
		if findings, _ := doctorFindings(ctx, start, aside, env, settings); len(findings) > 0 {
			said = " The vendor's own check says: " + strings.Join(findings, "; ") + "."
		}
		return fmt.Errorf("claude code launch: %w.%s (the --init-only start exited %d and printed %q)", errNotLoaded(settings), said, status, clip(out))
	}
	if err := os.Remove(marker); err != nil {
		return fmt.Errorf("claude code launch: clearing the settings marker: %w", err)
	}
	findings, err := doctorFindings(ctx, start, aside, env, settings)
	if err != nil {
		return fmt.Errorf("claude code launch: asking the vendor what it made of the settings file: %w", err)
	}
	if len(findings) > 0 {
		return fmt.Errorf("claude code launch: the vendor rejected part of the run's settings file, so the run would start with less than its policy and is refused: %s", strings.Join(findings, "; "))
	}
	return proveChecker(ctx, start, aside, settings, env)
}

// controlFile is the copy of the run's settings with one rule broken on
// purpose; controlRule is that rule, a deny rule with no closing bracket.
const (
	controlFile = "settings-control.json"
	controlRule = "Read(//saasy-control-rule-the-checker-must-name"
)

// proveChecker shows that the vendor's checker still reports the way
// doctorFindings reads it. Its report is text meant for a person: if a release
// words it differently, or names the file another way, a rule the vendor
// dropped from the run's settings would pass as "nothing found". So the
// checker is asked once more, about the same settings with one deny rule
// malformed on purpose, and it must name that file. A checker that stays
// silent about a rule known to be broken has shown nothing about the run's own
// file, and the run is refused.
//
// What this shows is that the checker still names a malformed permission
// rule, and still names it in a line with the file's path. It does not show
// that the checker would name every other kind of loss, a hook entry the
// vendor dropped or a key it stopped reading. Those have their own proofs:
// the session-start hook leaves the marker only if the hooks loaded, and the
// session's first message is checked for its permission mode, tools, MCP
// servers, and plugins.
func proveChecker(ctx context.Context, start starter, aside, settings string, env []string) error {
	findings, err := checkerControl(ctx, start, aside, settings, env)
	if err != nil {
		return fmt.Errorf("claude code launch: %w", err)
	}
	if len(findings) == 0 {
		return fmt.Errorf("claude code launch: the vendor's checker named nothing in a settings file with a deny rule broken on purpose (%s), so its silence about the run's own settings proves nothing and the run is refused. The checker's report may have changed with the CLI version", controlRule)
	}
	return nil
}

// checkerControl asks the vendor's checker about a copy of the settings with
// one deny rule broken on purpose, controlRule, written beside them as
// controlFile and removed after, and returns the lines of its report that
// name the copy: the step proveChecker and ProveLoad share.
func checkerControl(ctx context.Context, start starter, aside, settings string, env []string) ([]string, error) {
	raw, err := os.ReadFile(settings)
	if err != nil {
		return nil, fmt.Errorf("reading the settings back: %w", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("reading the settings back: %w", err)
	}
	perms, _ := doc["permissions"].(map[string]any)
	deny, ok := perms["deny"].([]any)
	if !ok {
		return nil, errors.New("the settings have no deny list to build the checker's control from")
	}
	perms["deny"] = append(deny, controlRule)
	broken, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	control := filepath.Join(filepath.Dir(settings), controlFile)
	defer os.Remove(control)
	if err := os.WriteFile(control, broken, 0o600); err != nil {
		return nil, fmt.Errorf("writing %s: %w", control, err)
	}
	findings, err := doctorFindings(ctx, start, aside, env, control)
	if err != nil {
		return nil, fmt.Errorf("asking the vendor about a settings file with a rule broken on purpose: %w", err)
	}
	return findings, nil
}

// doctorFindings runs the vendor's checker against the settings file and
// returns the lines that name it. The checker lists what it rejected, one
// line per finding, each starting with the file it was found in; lines
// about the user's own files are not this run's concern.
func doctorFindings(ctx context.Context, start starter, dir string, env []string, settings string) ([]string, error) {
	// The flag goes before the subcommand; after it, it is an unknown option.
	status, out, err := vendorCall(ctx, start, dir, env, "--settings", settings, "doctor")
	if err != nil {
		return nil, err
	}
	if status != 0 {
		return nil, fmt.Errorf("the vendor's doctor exited %d: %s", status, clip(out))
	}
	var findings []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, settings) {
			findings = append(findings, strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-")))
		}
	}
	return findings, nil
}

// starter is how a call starts the vendor CLI: command turns the program's
// arguments, and the folder it is to run in, into the command line to start,
// and from is the folder that is started in. A Builder's launch starts it
// inside the run's sandbox, never otherwise: the command line starts the
// sandbox runtime, from the run's own folder and never the clone. The
// Architect's proof (ProveLoad) starts the pinned file as itself, from an
// empty folder of the proof's own.
type starter struct {
	from    string
	command func(dir string, args []string) (name string, argv []string)
}

// vendorCall runs the CLI to completion in dir, as start starts it, with no
// input, and returns its exit status and what it printed.
func vendorCall(ctx context.Context, start starter, dir string, env []string, args ...string) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, preflightTimeout)
	defer cancel()
	binary, args := start.command(dir, args)
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = start.from
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// A call that runs past its limit, or whose caller stops, is ended by
	// SIGUSR2 to its group. Inside a Builder's boundary saasy takes it as
	// "sweep now" (policy.Supervise): it ends the CLI and stops what the call
	// left running in the boundary, which a kill of the group from here would
	// not reach; the sandbox wrapper and the boundary check do not handle the
	// signal, and end at once. The CLI started as itself, as the Architect's
	// proof starts it, takes the signal's default, its end. What is left of
	// the group a moment later is killed below.
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGUSR2) }
	cmd.WaitDelay = callWait
	// What a call prints is kept up to a bound; these calls print a few lines.
	out := &capped{max: 1 << 20}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return 0, "", fmt.Errorf("starting %s: %w", binary, err)
	}
	// A hook or helper the call started does not outlive it: saasy inside the
	// boundary stops what the CLI left running there, and what is left of the
	// group is killed a moment later. What saasy says of its sweep after
	// these calls is not read.
	defer func() { policy.StopGroup(cmd.Process.Pid, time.Now().Add(sweepWait)) }()
	err := cmd.Wait()
	// What the call itself printed: the line saasy inside leaves after it is
	// not the vendor's, and is quoted in no message about the vendor.
	printed := policy.WithoutSweepLines(out.String())
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, printed, nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return 0, printed, fmt.Errorf("%s %s did not finish in %s", binary, strings.Join(args, " "), preflightTimeout)
	case ctx.Err() != nil:
		return 0, printed, fmt.Errorf("%s %s was stopped before it finished: %w", binary, strings.Join(args, " "), ctx.Err())
	case errors.As(err, &exit):
		return exit.ExitCode(), printed, nil
	}
	return 0, printed, fmt.Errorf("running %s: %w", binary, err)
}

// capped is a buffer that keeps the first max bytes written to it and drops
// the rest, so a process cannot make the launcher hold whatever it prints.
// The buffer is a field and not embedded: os/exec copies a pipe with
// io.Copy, which takes a ReadFrom where the writer has one, and the buffer's
// own would read the whole stream past Write and its cap.
type capped struct {
	buf bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (c *capped) String() string { return c.buf.String() }

// withoutFlag removes a flag and the value that follows it.
func withoutFlag(args []string, flag string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == flag {
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out
}

// sandbox finds the sandbox runtime the session is started inside.
func (l *Launcher) sandbox() (string, error) {
	name := l.Sandbox
	if l.Node != "" {
		// Pinned: the runtime's file and its interpreter are named, and nothing
		// is looked up.
		if err := (policy.Runtime{Node: l.Node, File: name}).Check(); err != nil {
			return "", fmt.Errorf("claude code launch: %w", err)
		}
		return name, nil
	}
	if name == "" {
		name = "srt"
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("claude code launch: %q is not on the PATH; a builder session runs inside Anthropic's sandbox runtime (npm install -g @anthropic-ai/sandbox-runtime), and without it there is no boundary to run in: %w", name, err)
	}
	return filepath.Abs(path)
}

// login is the name the session runs as, passed as USER. It comes from the
// operating system, not from saasy's own environment, so a daemon started
// without USER gives its sessions the same name every time. (The vendor
// looks a keychain login up under it; a builder session logs in with its
// account's secret instead, or with Claude Code's own login in its
// subscription account's folder, which the keychain closed to the session
// leaves in the folder's file.)
func (l *Launcher) login() (string, error) {
	name := l.User
	if name == "" {
		u, err := user.Current()
		if err != nil {
			return "", fmt.Errorf("claude code launch: finding the current user's login name: %w", err)
		}
		name = u.Username
	}
	if name == "" || strings.ContainsAny(name, "=\x00\n") {
		return "", fmt.Errorf("claude code launch: login name %q cannot be passed to the session as USER", name)
	}
	return name, nil
}

// buildArgs is the whole command line. Nothing in it comes from the ticket
// or the clone except the model, the effort, and the run ID, which
// RunSpec.Validate has checked.
func buildArgs(spec runner.RunSpec, settings, mcp, instructions, plugin string) []string {
	tools := append([]string{}, policy.Tools...)
	if plugin != "" {
		tools = append(tools, skillTool)
	}
	args := []string{
		"--print",
		"--session-id", spec.RunID,
		"--settings", settings,
		// Empty: no user, project, or local settings file is loaded, so
		// nothing a repo commits can add a rule or a hook to a run.
		"--setting-sources", "",
		"--tools", strings.Join(tools, ","),
		"--mcp-config", mcp,
		"--strict-mcp-config",
		"--permission-mode", permissionMode,
		"--permission-prompts", "none",
		"--max-turns", strconv.Itoa(spec.Limits.MaxTurns),
		"--max-budget-usd", strconv.FormatFloat(spec.Limits.MaxBudgetUSD, 'f', 2, 64),
		"--output-format", "stream-json",
		"--verbose",
		"--model", spec.Model,
		"--effort", spec.Effort,
	}
	if plugin != "" {
		// The run's skills. The flag below would turn them off with the
		// commands; ticket text is kept from being read as a command by the
		// runner's own first line of the prompt.
		args = append(args, "--plugin-dir", plugin)
	} else {
		// No skills to call, so skills and commands are off whole.
		args = append(args, "--disable-slash-commands")
	}
	return append(args, "--append-system-prompt-file", instructions)
}

// environment is buildEnv with the real developer tools put on the PATH
// ahead of macOS's stand-ins. A machine where they cannot be found still
// launches: the stand-ins work, slowly and with errors on every call.
func (l *Launcher) environment(ctx context.Context, spec runner.RunSpec, preset policy.Preset, home, login, tmp, runtimeTmp, configDir string) map[string]string {
	env := buildEnv(spec, preset, home, login, tmp, runtimeTmp, configDir)
	find := l.ToolDir
	if find == nil {
		find = runner.DeveloperBin
	}
	dir, err := find(ctx)
	if err != nil {
		slog.Warn("builder run keeps macOS's stand-in developer tools on its PATH; git and make will print lookup errors inside the sandbox", "run", spec.RunID, "error", err)
		return env
	}
	env["PATH"] = runner.PathAheadOfShims(env["PATH"], dir)
	return env
}

// buildEnv is the session's whole environment: the base three, the
// preset's toolchain variables, the builder's declared extras, and what
// the run itself fixes. A preset or an extra that names one of the run's
// own variables is refused before this is called (runner.CheckEnv); the
// fixed entries still go in last, so the home directory, the login name,
// the temp directory, the ticket, the commit author, and what git reads its
// config from are the run's whatever came before.
func buildEnv(spec runner.RunSpec, preset policy.Preset, home, login, tmp, runtimeTmp, configDir string) map[string]string {
	env := runner.BaseEnv()
	// saasy's own PATH, less any entry that is not an absolute directory: an
	// empty or relative one is looked up in the working directory, which for
	// a session is the clone.
	env["PATH"] = runner.AbsolutePath(env["PATH"])
	for k, v := range preset.Env {
		env[k] = v
	}
	for k, v := range spec.ExtraEnv {
		env[k] = v
	}
	for k, v := range runner.GitEnv() {
		env[k] = v
	}
	env["HOME"] = home
	env["USER"] = login
	// With Apple's build tools on, Foundation's home is the run's own folder,
	// which Launch makes and the boundary opens, in place of the user's home,
	// which the boundary closes; HOME is left as it is.
	if spec.Apple.On() {
		env[policy.FoundationHomeEnv] = filepath.Join(spec.RunDir, policy.FoundationHomeFolder)
	}
	// The vendor's config directory for this run alone, and the login it
	// uses there: an api_key account's API key, in ANTHROPIC_API_KEY and no
	// other variable. The user's own config directory and keychain login are
	// outside the sandbox the session runs in. The key is in the environment
	// and nowhere else. On a subscription account the session's directory is
	// the account's folder, where Claude Code keeps its own login, and no
	// login variable is set at all; its load proof's is the run's own all the
	// same (Launch).
	env["CLAUDE_CONFIG_DIR"] = configDir
	if spec.LoginVar != "" {
		env[spec.LoginVar] = spec.LoginToken.Reveal()
	}
	// The session reaches its model API and nothing else: no updater, no
	// telemetry. The CLI version is the one the pin names.
	env["DISABLE_AUTOUPDATER"] = "1"
	env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
	// The vendor's default temp directory is one per user, shared by every
	// session on the machine; a run gets its own, short and outside the
	// run directory (runTmp).
	//
	// This environment is the sandbox runtime's, which hands it on to the
	// session it starts with one change: TMPDIR becomes the value of
	// CLAUDE_CODE_TMPDIR. So TMPDIR here is the runtime's own temp directory,
	// which the session can neither read nor write, and CLAUDE_CODE_TMPDIR the
	// run's, which the session gets as its TMPDIR.
	env["TMPDIR"] = runtimeTmp
	env["CLAUDE_CODE_TMPDIR"] = tmp
	// Commands run under bash whatever the user's login shell is. The vendor
	// applies the login shell's startup file to every command: with zsh as the
	// login shell, an alias of the user's reached a Builder's commands; named
	// by this variable, bash did not carry it. It is also the same shell on
	// every machine.
	env["CLAUDE_CODE_SHELL"] = "bash"
	env["SAASY_HOME"] = spec.Root
	env[hook.EnvTicket] = spec.Ticket
	env["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] = "1"
	// An @path in ticket text stays text instead of pulling the file in.
	env["CLAUDE_CODE_DISABLE_ATTACHMENTS"] = "1"
	env["GIT_AUTHOR_NAME"], env["GIT_COMMITTER_NAME"] = spec.AuthorName, spec.AuthorName
	env["GIT_AUTHOR_EMAIL"], env["GIT_COMMITTER_EMAIL"] = spec.AuthorEmail, spec.AuthorEmail
	return env
}

// transcriptPath finds the vendor's transcript of a session: under
// projects in the run's own vendor config directory, or in the history a
// subscription account's run moved into the run directory, in a folder named
// for the working directory with every other character turned into a dash
// (policy.HistoryFolder). If the folder is named some other way, the session
// ID still finds the file.
//
// The config directory is the session's to write, so what is found there is
// the session's word, not a record: the path is returned only for a plain file
// reached through no link, so that whoever copies or reads it later is not led
// to a file outside the run. The stream in the run directory is the record:
// the session cannot write it.
func transcriptPath(configDir, clone, session string) string {
	projects := filepath.Join(configDir, policy.LoginProjects)
	candidates := []string{filepath.Join(projects, policy.HistoryFolder(clone), session+".jsonl")}
	found, _ := filepath.Glob(filepath.Join(projects, "*", session+".jsonl"))
	for _, path := range append(candidates, found...) {
		if real, err := filepath.EvalSymlinks(path); err == nil && real == path && isFile(path) {
			return path
		}
	}
	return ""
}

// writeNew writes a file that must not be there yet, and never through a
// link.
func writeNew(path string, content []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(content); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// isFile reports whether path is a regular file itself, not a link to one.
func isFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

// loadedBy reports whether the settings marker was left by the given
// session: the session-start hook writes the session ID it was handed into
// it (hook.MarkLoaded). A marker from another start of the CLI is not this
// session's proof.
//
// The marker is a path in the run directory a session can write, so it is read
// as what it is and nothing else: opened without following a link and without
// waiting on a pipe, judged on the open file, and only its first bytes.
func loadedBy(marker, session string) bool {
	raw, err := safefs.Read(marker, 256)
	return err == nil && strings.TrimSpace(string(raw)) == session
}

// fileEnd returns the last max bytes of a file as they are, lines and all;
// nothing for a file that cannot be read.
func fileEnd(path string, max int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > max {
		if _, err := f.Seek(-max, io.SeekEnd); err != nil {
			return ""
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, max))
	if err != nil {
		return ""
	}
	return string(raw)
}
