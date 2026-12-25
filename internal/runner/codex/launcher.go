package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/hook"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/skill"
)

var (
	_ runner.Runner     = (*Launcher)(nil)
	_ runner.Instructor = (*Launcher)(nil)
	_ runner.Follower   = (*Launcher)(nil)
)

// Launcher runs a Builder's session on the pinned Codex, in the Claude
// launcher's shape wherever Codex asks for no other: inside saasy's boundary
// with Codex's own sandbox off, on a placeholder key, every request to OpenAI
// through the run's own broker, which alone holds the account's key
// (runner.RunSpec's BrokerKey), or on a subscription account reads its
// sign-in's current access token (BrokerTokens).
type Launcher struct {
	// Codex is the pinned Codex, its package copy's bin/codex
	// (config.Paths.PinnedCodex), whose whole package the boundary opens to
	// reading and running (policy.CodexPackage), and Version
	// its version; Saasy the saasy binary its hooks and `saasy bridge` run,
	// this process's own when empty; Home the user's home, which the boundary
	// closes, os.UserHomeDir when empty.
	Codex, Version, Saasy, Home string
	// ToolDir finds the real developer tools, runner.DeveloperBin when nil.
	ToolDir func(context.Context) (string, error)
	// Sandbox and Node are the pinned sandbox runtime and its interpreter, as
	// the Claude launcher's; RuntimeVersion the runtime's pinned version,
	// which the SOCKS route's proof's test seam reads (pin.RuntimeRoutesSOCKS).
	Sandbox, Node, RuntimeVersion string
	// OS is the platform, runtime.GOOS when empty; StopGrace the stop's
	// grace, 20 seconds when zero.
	OS        string
	StopGrace time.Duration
	// Prices are the machine's config's [prices].
	Prices map[string]config.Price
	// Managed are the places of Codex's system and managed config, which a
	// machine holding any of refuses a run (managedConfig when nil).
	Managed []string

	// startBroker starts the run's broker (broker.Start when nil); socksSeam
	// is the test seam that expects the SOCKS route open on a runtime without
	// its fix; tmpRoot and tmpLimit place the run's temp directory, as the
	// Claude launcher's; markerWait bounds a model request's wait for the
	// marker; configHead is put at the head of the run's config.toml, a key
	// the pinned Codex does not know, which its app server must refuse. Tests
	// set them.
	startBroker func(context.Context, broker.Setup) (proxy, error)
	socksSeam   bool
	tmpRoot     string
	tmpLimit    int
	markerWait  time.Duration
	configHead  string
}

// proxy is the run's broker as the launcher uses it (broker.Proxy).
type proxy interface {
	Socket() string
	CACert() string
	Runtime(pid int) error
	Done() <-chan struct{}
	End() *broker.End
	Totals() broker.Totals
	Stop() broker.Totals
}

// Files a launch writes into the run directory, beside the Codex folder.
const (
	streamFile   = "stream.jsonl"
	stderrFile   = "stderr.log"
	sandboxFile  = "sandbox.json"
	budgetsFile  = "budgets.toml"
	markerFile   = "settings-loaded"
	startDirName = "start"
	homeDirName  = "home"
	binDirName   = "bin"
)

// vendorHost is the one host Codex reaches, routed to the broker.
const vendorHost = broker.Host

// systemPath is Codex's own PATH: the system's folders, so that a shell the
// model names is the system's.
const systemPath = "/usr/bin:/bin:/usr/sbin:/sbin"

// managedConfig are Codex's system and managed config: read whatever the run's
// config says, an unreadable one fatal to its start.
func managedConfig(user string) []string {
	return []string{
		"/etc/codex/config.toml", "/etc/codex/requirements.toml", "/etc/codex/managed_config.toml",
		"/Library/Managed Preferences/com.openai.codex.plist",
		filepath.Join("/Library/Managed Preferences", user, "com.openai.codex.plist"),
	}
}

// noCoreDumps turns core dumps off for the process before the broker is
// handed the account's key or sign-in; a test sees when it is called.
var noCoreDumps = credentials.NoCoreDumps

// promptHeader opens every prompt, as the Claude launcher's.
const promptHeader = "You are working ticket %s. The ticket follows; it is the work to do.\n\n"

// The causes the launcher ends a session's context with.
var (
	errSessionLimit = errors.New("the session's own time limit passed")
	errBrokerEnded  = errors.New("the broker said the run must end")
)

// Ready is what stops every Codex launch on this machine before a claim: a
// platform not proven, no pinned Codex or runtime, and Codex's system or
// managed config, each named.
func (l *Launcher) Ready() error {
	if goos := cmp(l.OS, runtime.GOOS); goos != "darwin" {
		return fmt.Errorf("codex launch: builder runs are enabled on macOS only; the sandbox a session runs inside has not been proven on %s yet", goos)
	}
	if info, err := os.Stat(l.Codex); !filepath.IsAbs(l.Codex) || err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("codex launch: the pinned Codex %q is not a file at an absolute path; `saasy pin set` pins it", l.Codex)
	}
	if err := (policy.Runtime{Node: l.Node, File: l.Sandbox}).Check(); l.Node != "" && err != nil {
		return fmt.Errorf("codex launch: %w", err)
	}
	managed := l.Managed
	if managed == nil {
		managed = managedConfig(os.Getenv("USER"))
	}
	for _, path := range managed {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("codex launch: this machine holds Codex's system or managed config at %s, which Codex reads whatever a run's config says (an unreadable one stops its start), so no Codex run starts here; remove it, or run Codex Builders on another machine", path)
		}
	}
	return nil
}

// Instructed is runner.Instructor's, for a run before its claim: spec with the
// run's skills' list as Codex's instructions hold it, and with what its bounds
// name as the launch would name it (bounded).
func (l *Launcher) Instructed(spec runner.RunSpec) (runner.RunSpec, error) {
	files, err := skill.Load(spec.SkillDirs)
	if err != nil {
		return spec, fmt.Errorf("codex launch: %w", err)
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
// the same bytes: each folder the bounds name at its true location, as the
// sandbox sees it, the run directory's paths the boundary opens to writing,
// and the Codex folder's names it closes again.
func bounded(spec runner.RunSpec) (runner.RunSpec, error) {
	for _, path := range []*string{&spec.RunDir, &spec.Clone, &spec.Cache} {
		real, err := policy.TrueLocation(*path)
		if err != nil {
			return spec, fmt.Errorf("codex launch: %w", err)
		}
		*path = real
	}
	files, dirs := closedIn(filepath.Join(spec.RunDir, homeName))
	spec.RunWrites, spec.RunClosed = runWrites(spec.RunDir, spec.BridgeToken != ""), append(files, dirs...)
	return spec, nil
}

// runWrites are the paths in the run directory a Codex session's boundary
// opens to writing (policy.Confine) other than the preset's write paths: the
// Codex folder, the marker, the guard's record, and with a bridge its calls
// folder.
func runWrites(runDir string, bridged bool) []string {
	writes := []string{filepath.Join(runDir, homeName), filepath.Join(runDir, markerFile), filepath.Join(runDir, policy.GuardRecordFile)}
	if bridged {
		writes = append(writes, filepath.Join(runDir, policy.BridgeFolder, policy.BridgeCallsFolder))
	}
	return writes
}

func cmp(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Launch runs the session: the run's Codex folder written; the broker started;
// the boundary written with the broker's route; the proofs made; the session
// started through the runtime and saasy's supervisor, the runtime named to the
// broker; the session stopped when the broker says the run must end; the
// broker stopped once the session has ended; and the result read from the
// stream, the broker's totals, and the closed files.
func (l *Launcher) Launch(ctx context.Context, spec runner.RunSpec) (runner.RunResult, error) {
	res := runner.RunResult{Denials: []runner.Denial{}, CLIVersion: l.Version}
	if err := spec.Validate(); err != nil {
		return res, fmt.Errorf("codex launch: %w", err)
	}
	if _, _, err := runner.Resolve(config.VendorCodex, spec.Model, spec.Effort, "", ""); err != nil {
		return res, fmt.Errorf("codex launch: %w", err)
	}
	if !config.ValidAccountName(spec.Account) || spec.BrokerKey == "" && spec.BrokerTokens == nil {
		return res, fmt.Errorf("codex launch: the run names no account %q, or was handed no API key of it, nor its sign-in, for its broker", spec.Account)
	}
	if err := l.Ready(); err != nil {
		return res, err
	}
	w, err := l.prepare(ctx, &spec)
	if err != nil {
		return res, err
	}
	defer w.cleanup()
	res.StreamPath, res.StderrPath = filepath.Join(spec.RunDir, streamFile), filepath.Join(spec.RunDir, stderrFile)
	if err := w.prove(ctx, spec, l); err != nil {
		if errors.Is(err, errUntrusted) {
			res.Failed, res.End = true, runner.EndUntrusted
		}
		return res, err
	}
	return w.session(ctx, spec, l, res)
}

// work is one launch's paths and parts, from prepare to the result.
type work struct {
	home, codexHome, clone, marker, tmp, runtimeTmp, startDir string
	entries                                                   []hookEntry
	skills                                                    []string
	pol                                                       policy.Policy
	preset                                                    policy.Preset
	box                                                       boxed
	agents                                                    string
	before                                                    map[string]string
	broker                                                    proxy
	stopped                                                   bool
	release                                                   func()
	peers                                                     int
	cleanups                                                  []func()
}

func (w *work) cleanup() {
	if w.broker != nil && !w.stopped {
		w.broker.Stop()
	}
	if w.release != nil {
		w.release()
	}
	for i := len(w.cleanups) - 1; i >= 0; i-- {
		w.cleanups[i]()
	}
}

// prepare writes the run's files and starts its broker.
func (l *Launcher) prepare(ctx context.Context, spec *runner.RunSpec) (w *work, err error) {
	w = &work{}
	defer func() {
		if err != nil {
			w.cleanup()
		}
	}()
	home := l.Home
	if home == "" {
		if home, err = os.UserHomeDir(); err != nil {
			return w, fmt.Errorf("codex launch: locating the home directory: %w", err)
		}
	}
	saasy := l.Saasy
	if saasy == "" {
		if saasy, err = os.Executable(); err != nil {
			return w, fmt.Errorf("codex launch: locating the saasy binary: %w", err)
		}
	}
	if err := os.MkdirAll(spec.RunDir, 0o700); err != nil {
		return w, fmt.Errorf("codex launch: %w", err)
	}
	// Every path a rule names at its true location, as the sandbox sees it.
	for _, p := range []*string{&home, &saasy, &spec.Root} {
		if *p, err = policy.TrueLocation(*p); err != nil {
			return w, fmt.Errorf("codex launch: %w", err)
		}
	}
	if *spec, err = bounded(*spec); err != nil {
		return w, err
	}
	if spec.Credentials != "" {
		if spec.Credentials, err = policy.TrueLocation(spec.Credentials); err != nil {
			return w, fmt.Errorf("codex launch: %w", err)
		}
	}
	codex, err := policy.TrueLocation(l.Codex)
	if err != nil {
		return w, fmt.Errorf("codex launch: %w", err)
	}
	w.home, w.clone = home, spec.Clone
	run := spec.RunDir
	w.codexHome, w.marker, w.startDir = filepath.Join(run, homeName), filepath.Join(run, markerFile), filepath.Join(run, startDirName)
	// The Codex folder must be new, as the Claude launcher's config folder:
	// a run directory is launched in once.
	for _, dir := range []string{w.codexHome, filepath.Join(run, homeDirName), w.startDir, filepath.Join(run, binDirName), filepath.Join(w.codexHome, rulesDir), filepath.Join(w.codexHome, skillsDir)} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return w, fmt.Errorf("codex launch: %s cannot be made new (a run directory is launched in once): %w", dir, err)
		}
	}
	// saasy alone in a folder of its own, first on the commands' PATH, so
	// that `saasy bridge` is this binary and nothing else is put ahead.
	if err := os.Symlink(saasy, filepath.Join(run, binDirName, "saasy")); err != nil {
		return w, fmt.Errorf("codex launch: %w", err)
	}
	if w.tmp, w.runtimeTmp, err = l.temps(); err != nil {
		return w, err
	}
	w.cleanups = append(w.cleanups, func() { os.RemoveAll(w.tmp); os.RemoveAll(w.runtimeTmp) })
	if within(w.tmp, w.codexHome) {
		return w, fmt.Errorf("codex launch: the Codex folder %s lies under the run's temp directory, where Codex refuses to set up", w.codexHome)
	}
	if w.preset, err = spec.Preset.Expand(policy.Vars{Home: home, Run: run, Clone: spec.Clone, Cache: spec.Cache}); err != nil {
		return w, err
	}
	for _, check := range []error{runner.CheckEnv("preset "+w.preset.Name, w.preset.Env), runner.CheckEnv("preset "+w.preset.Name+", prefetch_env", w.preset.PrefetchEnv), w.preset.OutsideClone(spec.Clone)} {
		if check != nil {
			return w, fmt.Errorf("codex launch: %w", check)
		}
	}
	for _, dir := range w.preset.WritePaths {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return w, err
		}
	}
	for _, list := range [][]string{w.preset.ReadPaths, w.preset.WritePaths} {
		for i := range list {
			if list[i], err = policy.TrueLocation(list[i]); err != nil {
				return w, fmt.Errorf("codex launch: %w", err)
			}
		}
	}
	skills, err := copySkills(w.codexHome, spec.SkillDirs)
	if err != nil {
		return w, err
	}
	if skillList(skills) != spec.SkillList {
		return w, fmt.Errorf("codex launch: the run's skills are not the ones its instructions were checked with before its claim: a skill under %s was added, changed, or taken away since. Start the run again", strings.Join(spec.SkillDirs, ", "))
	}
	for _, s := range skills {
		w.skills = append(w.skills, s.Name)
	}
	var folders bridge.Folders
	if spec.BridgeToken != "" {
		if folders, err = bridge.Prepare(run); err != nil {
			return w, fmt.Errorf("codex launch: %w", err)
		}
		// The run token beside the bridge folder, where `saasy bridge` reads
		// it on every call, and in no environment: every command the session
		// runs inherits the environment, and a token there would reach its
		// output, its logs, and what it commits by accident.
		if err := writeNew(policy.BridgeTokenPath(run), []byte(spec.BridgeToken.Reveal()+"\n"), 0o600); err != nil {
			return w, fmt.Errorf("codex launch: writing the run token: %w", err)
		}
	}
	budgets := ""
	if len(spec.Budgets) > 0 {
		budgets = filepath.Join(run, budgetsFile)
		if err := writeNew(budgets, spec.Budgets, 0o600); err != nil {
			return w, fmt.Errorf("codex launch: %w", err)
		}
	}
	presetFile := filepath.Join(run, policy.GuardPresetFile)
	raw, err := policy.GuardPresetJSON(w.preset)
	if err == nil {
		err = writeNew(presetFile, raw, 0o600)
	}
	if err != nil {
		return w, fmt.Errorf("codex launch: writing the guard's preset: %w", err)
	}
	// AGENTS.md, the run's instructions as runner.Instructions builds them for
	// Codex, its bounds naming the Codex folder writable but for its closed
	// names (bounded).
	files, dirs := closedIn(w.codexHome)
	if w.agents, err = runner.Instructions(*spec, spec.SkillList); err != nil {
		return w, err
	}
	// Core dumps off while this process holds the account's key or access
	// tokens in memory, which its broker holds for the run.
	if err := noCoreDumps(); err != nil {
		return w, fmt.Errorf("codex launch: %w", err)
	}
	rules, err := policy.CodexRules(w.preset)
	if err != nil {
		return w, err
	}
	repo, err := repoSkills(spec.Clone)
	if err != nil {
		return w, err
	}
	hooksPath := filepath.Join(w.codexHome, hooksFile)
	w.entries = hookSet(saasy, w.marker, spec.Ticket, presetFile, filepath.Join(run, policy.GuardRecordFile), budgets)
	env, err := l.commandsEnv(ctx, *spec, w, run)
	if err != nil {
		return w, err
	}
	conf := configTOML(homeConfig{
		Model: spec.Model, Effort: spec.Effort, Window: config.ContextWindow(config.VendorCodex, spec.Model),
		Clone: spec.Clone, Hooks: hooksPath, Entries: w.entries, RepoSkills: repo, Env: env, Proxy: len(w.preset.Hosts) > 0,
	})
	for name, text := range map[string][]byte{
		configFile: []byte(l.configHead + conf), agentsFile: []byte(w.agents), authFile: placeholderAuth(), hooksFile: hooksJSON(w.entries),
		filepath.Join(rulesDir, policy.RulesFile): []byte(rules),
	} {
		if err := writeNew(filepath.Join(w.codexHome, name), text, 0o600); err != nil {
			return w, fmt.Errorf("codex launch: writing the Codex folder: %w", err)
		}
	}
	if w.before, err = snapshot(w.codexHome); err != nil {
		return w, fmt.Errorf("codex launch: reading the Codex folder back: %w", err)
	}
	// The broker, its socket swept of a killed run's (sockets).
	wait := l.markerWait
	if wait == 0 {
		wait = time.Minute
	}
	start := l.startBroker
	if start == nil {
		start = func(ctx context.Context, s broker.Setup) (proxy, error) { return broker.Start(ctx, s) }
	}
	w.broker, w.release, err = sweptStart(ctx, spec.Root, start, broker.Setup{
		RunID: spec.RunID, Root: spec.Root, RunDir: run, Account: spec.Account, Key: spec.BrokerKey, Tokens: spec.BrokerTokens,
		Model: spec.Model, Effort: spec.Effort,
		MaxTurns: spec.Limits.MaxTurns, MaxBudgetUSD: spec.Limits.MaxBudgetUSD, Bound: spec.Limits.Timeout + time.Hour,
		Prices: l.Prices, Marker: w.marker, MarkerWait: wait,
	})
	if err != nil {
		return w, fmt.Errorf("codex launch: %w", err)
	}
	// The boundary, the Claude launcher's with Codex's own (policy.Confine).
	w.pol = policy.Policy{
		Home: home, Root: spec.Root, Clone: spec.Clone, RunDir: run, Tmp: w.tmp, RuntimeTmp: w.runtimeTmp,
		Preset: w.preset, ReadOnly: canonAll(spec.ReadOnly), DenyRead: canonAll(spec.DenyRead), Credentials: spec.Credentials,
		Saasy: saasy, Bridge: spec.BridgeToken != "", BridgeCalls: folders.Calls, Marker: w.marker,
		GuardRecord: filepath.Join(run, policy.GuardRecordFile),
		ConfigDir:   w.codexHome, StartDir: w.startDir, Protected: spec.Protected,
		VendorRead: []string{codex, policy.CodexPackage(codex)}, VendorHosts: []string{vendorHost},
		CodexClosedFiles: files, CodexClosedDirs: dirs, BrokerSocket: w.broker.Socket(), BrokerCA: w.broker.CACert(),
	}
	confinement, err := policy.Confine(w.pol)
	if err != nil {
		return w, err
	}
	settings, err := policy.SandboxRuntimeSettings(confinement)
	if err != nil {
		return w, err
	}
	boundary := filepath.Join(run, sandboxFile)
	if err := writeNew(boundary, settings, 0o600); err != nil {
		return w, fmt.Errorf("codex launch: %w", err)
	}
	grace := l.grace()
	w.box = boxed{
		runtime: policy.Runtime{Node: l.Node, File: l.Sandbox}, settings: boundary, saasy: saasy, from: w.startDir, codex: codex,
		confined: policy.Confined{Outside: os.Getpid(), Closed: home}, grace: max(grace-max(grace/4, 2*time.Second), 0),
		env:   runner.EnvList(codexEnv(filepath.Join(run, homeDirName), w.tmp, w.runtimeTmp, w.codexHome, w.broker.CACert())),
		files: run,
	}
	return w, nil
}

// codexEnv is Codex's own environment, whole: the system's folders alone on
// its PATH, the run's empty home, its Codex folder and the broker's CA, and
// the temp directories as the runtime takes them: TMPDIR the runtime's own,
// CLAUDE_CODE_TMPDIR the one it hands Codex as TMPDIR. No API key, none of
// OPENAI_API_KEY, CODEX_API_KEY (which codex exec reads ahead of auth.json),
// OPENAI_ORGANIZATION, and OPENAI_PROJECT, whatever saasy's own environment
// holds, and no secret of saasy's: the account's key is the broker's alone.
func codexEnv(home, tmp, runtimeTmp, codexHome, ca string) map[string]string {
	return map[string]string{
		"PATH": systemPath, "HOME": home, "TMPDIR": runtimeTmp, "CLAUDE_CODE_TMPDIR": tmp,
		"CODEX_HOME": codexHome, "CODEX_CA_CERTIFICATE": ca,
	}
}

// commandsEnv is the commands' environment, which config.toml sets whole: the
// run's PATH, saasy's folder of its own first, then the real developer tools
// ahead of macOS's stand-ins; the run's home and temp directory, and zsh's
// TMPPREFIX in it, since zsh writes a here-document's temp file there and not
// in TMPDIR, at /tmp/zsh where none is set, which the boundary closes; git's
// and the commit author's; the preset's and the Builder's own; the bridge's
// folder and the ticket. No secret.
func (l *Launcher) commandsEnv(ctx context.Context, spec runner.RunSpec, w *work, run string) (map[string]string, error) {
	env := map[string]string{}
	for k, v := range w.preset.Env {
		env[k] = v
	}
	for k, v := range spec.ExtraEnv {
		env[k] = v
	}
	if err := runner.CheckEnv("the builder's extra environment", spec.ExtraEnv); err != nil {
		return nil, fmt.Errorf("codex launch: %w", err)
	}
	for k, v := range runner.GitEnv() {
		env[k] = v
	}
	path := runner.AbsolutePath(os.Getenv("PATH"))
	find := l.ToolDir
	if find == nil {
		find = runner.DeveloperBin
	}
	if dir, err := find(ctx); err == nil {
		path = runner.PathAheadOfShims(path, dir)
	} else {
		slog.Warn("builder run keeps macOS's stand-in developer tools on its PATH", "run", spec.RunID, "error", err)
	}
	env["PATH"] = filepath.Join(run, binDirName) + string(os.PathListSeparator) + path
	env["HOME"], env["TMPDIR"], env["TMPPREFIX"] = filepath.Join(run, homeDirName), w.tmp, filepath.Join(w.tmp, "zsh")
	env["GIT_AUTHOR_NAME"], env["GIT_COMMITTER_NAME"] = spec.AuthorName, spec.AuthorName
	env["GIT_AUTHOR_EMAIL"], env["GIT_COMMITTER_EMAIL"] = spec.AuthorEmail, spec.AuthorEmail
	env[hook.EnvTicket] = spec.Ticket
	if spec.BridgeToken != "" {
		env[policy.BridgeDirEnv] = filepath.Join(run, policy.BridgeFolder)
	}
	return env, nil
}

// prove makes the proofs before the session, each answer kept in the run
// directory as proof-<name>.
func (w *work) prove(ctx context.Context, spec runner.RunSpec, l *Launcher) error {
	run := spec.RunDir
	w.box.secrets = runSecrets(ctx, spec)
	// The boundary check, with the Codex folder's closed names, the broker's
	// socket, and the SOCKS route, as the Claude launcher's.
	canary := filepath.Join(spec.Root, ".boundary-canary-"+spec.RunID)
	defer os.Remove(canary)
	if err := os.WriteFile(canary, []byte("a builder session must not be able to read this file\n"), 0o600); err != nil {
		return fmt.Errorf("codex launch: writing the boundary check's canary: %w", err)
	}
	test, err := w.pol.SelfTest(canary)
	if err != nil {
		return fmt.Errorf("codex launch: %w", err)
	}
	test.SOCKSOpen = l.socksSeam && !pin.RuntimeRoutesSOCKS(l.RuntimeVersion)
	marked, err := policy.MarkRuntimeTmp(w.runtimeTmp)
	if err != nil {
		return fmt.Errorf("codex launch: %w", err)
	}
	status, out, errOut, err := w.box.callSaasy(ctx, test.Args())
	keep(run, "boundary.txt", out+errOut)
	if err != nil {
		return fmt.Errorf("codex launch: checking that the sandbox enforces the run's boundary: %w", err)
	}
	if err := policy.CheckReport(out, test.Expected()); err != nil || status != 0 {
		return untrusted(proofBoundary, filepath.Join(run, sandboxFile), "%v (exited %d)", err, status)
	}
	if err := policy.RuntimeTmpUsed(w.runtimeTmp, marked); err != nil {
		return untrusted(proofBoundary, filepath.Join(run, sandboxFile), "%v", err)
	}
	// The input the model would be given, its answer and what it wrote on its
	// standard error kept apart, whatever ended it. One that failed or ended
	// other than with 0 is the launch's error, its answer unjudged: Codex's
	// own words say why, a panic on a write among them. Codex 0.177.4 refuses
	// --strict-config for debug, and takes it for exec and the bare
	// app-server.
	ended, out, errOut, err := w.box.call(ctx, w.clone, nil, w.box.codex, "-C", w.clone, "debug", "prompt-input", "saasy's proof of the run's input")
	keep(run, "prompt-input.json", out)
	stderr := codexSaid(ctx, spec, errOut)
	keep(run, "prompt-input-stderr.txt", stderr)
	said := ""
	if stderr != "" {
		said = fmt.Sprintf("; on its standard error it wrote %q", stderr)
	}
	switch {
	case err != nil:
		return fmt.Errorf("codex launch: %s: %w%s", proofPrompt, err, said)
	case !ended.Success() && said == "":
		return fmt.Errorf("codex launch: %s ended with %s, and wrote nothing on its standard error", proofPrompt, endedWith(ended))
	case !ended.Success():
		return fmt.Errorf("codex launch: %s ended with %s%s", proofPrompt, endedWith(ended), said)
	}
	if err := judgePrompt(out, w.agents, filepath.Join(w.codexHome, agentsFile)); err != nil {
		return err
	}
	// The hooks and the skills, as the app server lists them, and what it
	// wrote on its standard error, kept for people and quoted where it did
	// not answer: Codex's own words, a key of the config it refused among
	// them. The refusal is judged by its stage alone, as any proof's.
	hooks, skills, said, errOut, err := w.box.appServer(ctx, w.clone)
	keep(run, "app-server.jsonl", said)
	stderr = codexSaid(ctx, spec, errOut)
	keep(run, "app-server-stderr.txt", stderr)
	if err != nil {
		if stderr != "" {
			return untrusted(proofHooks, filepath.Join(w.codexHome, hooksFile), "%v; on its standard error it wrote %q", err, stderr)
		}
		return untrusted(proofHooks, filepath.Join(w.codexHome, hooksFile), "%v", err)
	}
	if err := judgeHooks(hooks, w.entries, filepath.Join(w.codexHome, hooksFile)); err != nil {
		return err
	}
	if err := judgeSkills(skills, w.skills, w.codexHome); err != nil {
		return err
	}
	if err := w.proveRules(ctx, spec); err != nil {
		return err
	}
	// What the broker refused of the proofs' own connections, as the peer it
	// does not take; any more during the session is the session's.
	w.peers = w.broker.Totals().Refusals[broker.KindPeer]
	return nil
}

// endedWith says how a proof call ended. Its program runs under start-in,
// which reports a program a signal ended as 128 and the signal's number, a
// status the runtime passes on: a status above 128 is said with the signal it
// stands for. One a signal ended itself, the runtime or start-in, is said by
// that signal.
func endedWith(ended *os.ProcessState) string {
	n := ended.ExitCode() - 128
	if sig := syscall.Signal(n); n > 0 && !strings.HasPrefix(sig.String(), "signal ") {
		return fmt.Sprintf("%s, as start-in reports a program signal %d (%s) ended", ended, n, sig)
	}
	return ended.String()
}

// proveRules is the rules' proof, each answer of execpolicy check read by its
// JSON. Every answer read so far is kept as proof-execpolicy.txt whichever
// way it returns, each one's standard error made one line, the run's secrets
// taken out (codexSaid).
func (w *work) proveRules(ctx context.Context, spec runner.RunSpec) error {
	rules := filepath.Join(w.codexHome, rulesDir, policy.RulesFile)
	var answers strings.Builder
	defer func() { keep(spec.RunDir, "execpolicy.txt", answers.String()) }()
	for _, c := range rulesChecks(w.preset) {
		args := []string{w.box.codex, "execpolicy", "check", "--rules", rules}
		if c.resolve {
			args = append(args, "--resolve-host-executables")
		}
		_, out, errOut, err := w.box.call(ctx, w.clone, nil, append(append(args, "--"), c.argv...)...)
		answers.WriteString(c.describe + "\n" + out + "\n")
		if said := codexSaid(ctx, spec, errOut); said != "" {
			answers.WriteString("on its standard error: " + said + "\n")
		}
		if err != nil {
			return fmt.Errorf("codex launch: %s: %w", proofRules, err)
		}
		if err := judgeRule(c, out, rules); err != nil {
			return err
		}
	}
	return nil
}

// runSecrets are the run's secrets the launcher holds, which nothing it keeps
// or quotes of Codex's words may carry: the bridge's token, a login, the
// account's key, and its current access token where the run holds a sign-in.
func runSecrets(ctx context.Context, spec runner.RunSpec) []string {
	secrets := []string{spec.BridgeToken.Reveal(), spec.LoginToken.Reveal(), spec.BrokerKey.Reveal()}
	if spec.BrokerTokens != nil {
		if access, err := spec.BrokerTokens.AccessToken(ctx); err == nil {
			secrets = append(secrets, access)
		}
	}
	return secrets
}

// codexSaid is what a Codex call wrote on its standard error as it is kept
// and quoted (appServerSaid), "" where it wrote nothing: prompt-input's, the
// app server's, and execpolicy's.
func codexSaid(ctx context.Context, spec runner.RunSpec, errOut string) string {
	if errOut == "" {
		return ""
	}
	return appServerSaid(errOut, runSecrets(ctx, spec))
}

// callSaasy runs the boundary check, saasy in place of Codex, from the run's
// empty folder. A check its bound or its caller stopped is an error, never an
// exit status: the kill at the bound ends it as a signal would, which Wait
// reports as an exit.
func (b boxed) callSaasy(ctx context.Context, args []string) (int, string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, proofTimeout)
	defer cancel()
	name, argv := b.runtime.Command(b.settings, append([]string{b.saasy, policy.CheckCommand}, args...))
	cmd := exec.CommandContext(ctx, name, argv...)
	cmd.Dir, cmd.Env = b.from, b.env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	out, errOut := &capped{max: 1 << 20}, &capped{max: 1 << 20}
	cmd.Stdout, cmd.Stderr = out, errOut
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, out.String(), errOut.String(), nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return 0, out.String(), errOut.String(), fmt.Errorf("%s did not finish in %s", proofBoundary, proofTimeout)
	case ctx.Err() != nil:
		return 0, out.String(), errOut.String(), fmt.Errorf("%s was stopped before it finished: %w", proofBoundary, ctx.Err())
	case errors.As(err, &exit):
		return exit.ExitCode(), out.String(), errOut.String(), nil
	}
	return 0, out.String(), errOut.String(), err
}

// session runs `codex exec --json --strict-config -C <clone> -` through the
// runtime and saasy's supervisor, the prompt on stdin after the runner's
// line, and reads its end (verdict).
func (w *work) session(ctx context.Context, spec runner.RunSpec, l *Launcher, res runner.RunResult) (runner.RunResult, error) {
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
	limited, unlimit := context.WithTimeoutCause(ctx, spec.Limits.Timeout, errSessionLimit)
	defer unlimit()
	runCtx, cancel := context.WithCancelCause(limited)
	defer cancel(nil)
	name, args := w.box.command(w.clone, []string{w.box.codex, "exec", "--json", "--strict-config", "-C", w.clone, "-"})
	cmd := exec.CommandContext(runCtx, name, args...)
	cmd.Dir, cmd.Env = w.startDir, w.box.env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdin = strings.NewReader(fmt.Sprintf(promptHeader, spec.Ticket) + spec.Prompt)
	cmd.Stdout, cmd.Stderr = stream, stderr
	var stopAsked atomic.Int64
	cmd.Cancel = func() error {
		stopAsked.CompareAndSwap(0, time.Now().UnixNano())
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}
	grace := l.grace()
	cmd.WaitDelay = grace
	// The marker the session leaves is its own: a stale one is cleared.
	if err := os.Remove(w.marker); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return res, fmt.Errorf("codex launch: clearing the session-start marker: %w", err)
	}
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return res, fmt.Errorf("starting %s: %w", name, err)
	}
	// The runtime, the one peer the broker's socket takes, named once, now.
	if err := w.broker.Runtime(cmd.Process.Pid); err != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		return res, fmt.Errorf("codex launch: naming the runtime to the broker: %w", err)
	}
	group := filepath.Join(spec.RunDir, runner.GroupFile)
	if err := writeNew(group, []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		slog.Warn("the session's process group could not be written to the run directory", "run", spec.RunID, "error", err)
	}
	defer os.Remove(group)
	swept := false
	defer func() {
		if !swept {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}()
	// The broker's Done is a notification: the session is stopped as a
	// Claude session is at its limit, and the broker stopped once it ended.
	go func() {
		select {
		case <-w.broker.Done():
			cancel(errBrokerEnded)
		case <-runCtx.Done():
		}
	}()
	runErr := cmd.Wait()
	cause := context.Cause(runCtx)
	until := time.Now().Add(2 * time.Second)
	if asked := stopAsked.Load(); asked != 0 {
		until = time.Unix(0, asked).Add(grace)
	}
	policy.StopGroup(cmd.Process.Pid, until)
	swept = true
	res.Duration = time.Since(started)
	totals := w.broker.Stop()
	w.stopped = true
	end := w.broker.End()
	var exit *exec.ExitError
	switch {
	case runErr == nil:
	case errors.As(runErr, &exit):
		res.ExitStatus = exit.ExitCode()
	case cause != nil:
		res.ExitStatus = -1
	default:
		res.Failed, res.End = true, runner.EndUntrusted
		return res, fmt.Errorf("running %s: %w", name, runErr)
	}
	switch stopped, state, found := policy.ReadSweepLine(fileEnd(res.StderrPath, 4<<10)); {
	case !found:
		res.Unswept = "the process that was to stop what the session left running did not report: it was stopped first, or did not run"
	case state == policy.SweepLeft:
		res.Leftover = stopped
	case state != policy.SweepStopped:
		res.Unswept = clip(state)
	}
	s, err := readSession(res.StreamPath)
	if err != nil {
		res.Failed, res.End = true, runner.EndUntrusted
		return res, fmt.Errorf("codex session %s: its stream cannot be read: %w", spec.RunID, err)
	}
	fill(&res, s, totals, spec.Model)
	guarded := filepath.Join(spec.RunDir, policy.GuardRecordFile)
	res.Denials, res.DenialNotes = guardDenials(guarded)
	res.DenialsIn = "the guard's record " + guarded
	after, err := snapshot(w.codexHome)
	if err == nil && changed(w.before, after) != "" {
		err = fmt.Errorf("%s was changed during the session", changed(w.before, after))
	}
	return res, verdict(&res, s, end, totals, stopOf(cause), err, w.marker, totals.Refusals[broker.KindPeer] > w.peers, spec)
}

// stopOf names the stop that ended a session's context by its cause, as
// runner.RunResult.End says it, "broker" for the broker's end, "" for none:
// the session's own time limit runner.EndSessionLimit, which the broker's
// refusal of a request the run's rules refuse outranks in verdict whichever
// came first.
func stopOf(cause error) string {
	switch {
	case cause == nil:
		return ""
	case errors.Is(cause, errBrokerEnded):
		return "broker"
	case errors.Is(cause, errSessionLimit):
		return runner.EndSessionLimit
	}
	return runner.EndCancelled
}

// fill takes the result's counts from the broker's totals, never the session's
// files, which the session can write: the turns, the dollars and whether any
// were estimated, the five tokens, the models that answered and a swap among
// them; its thread and last message from the stream. A run on an API key has
// no usage windows.
func fill(res *runner.RunResult, s session, t broker.Totals, model string) {
	res.SessionID, res.Summary = s.thread, s.summary
	res.Turns, res.CostUSD, res.Models = t.Turns, t.USD, t.Models
	res.CostFrom = runner.CostBroker
	if t.Estimated > 0 {
		res.CostFrom = runner.CostEstimate
	}
	res.Tokens = &runner.Tokens{Input: t.Tokens.Input, Cached: t.Tokens.Cached, CacheWrites: t.Tokens.CacheWrite, Output: t.Tokens.Output, Reasoning: t.Tokens.Reasoning}
	res.Model = model
	if len(t.Models) > 0 {
		res.Model = t.Models[0]
	}
	res.ModelSubstituted = slices.ContainsFunc(t.Models, func(m string) bool { return m != model })
}

// guardRecordMax bounds what the launcher reads of the guard's record.
const guardRecordMax = 1 << 20

// guardDenials reads the guard's own record at path into the run's denials, a
// call each, read through no link and bounded, since the session can write the
// file: a line that is not one the guard writes (policy.GuardRefusal, its tool
// and reason said, within its bound) is counted and named, and a file past the
// bound is named, what is past it unread, each in a note apart from the
// denials, which count refusals alone; neither is taken for more. No file is
// no refusal.
func guardDenials(path string) (denials []runner.Denial, notes []string) {
	denials = []runner.Denial{}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return denials, nil
	}
	var raw []byte
	if err == nil {
		defer f.Close()
		if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
			err = fmt.Errorf("it is not a plain file")
		} else {
			raw, err = io.ReadAll(io.LimitReader(f, guardRecordMax+1))
		}
	}
	if err != nil {
		return denials, []string{fmt.Sprintf("the guard's record %s could not be read: %v", path, err)}
	}
	// Past the bound, the lines read are those it holds whole.
	past := len(raw) > guardRecordMax
	if past {
		raw = raw[:bytes.LastIndexByte(raw[:guardRecordMax], '\n')+1]
	}
	unread := 0
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var r policy.GuardRefusal
		switch {
		case len(bytes.TrimSpace(line)) == 0:
		case len(line) > policy.GuardRefusalMax, json.Unmarshal(line, &r) != nil, r.Tool == "", r.Reason == "":
			unread++
		default:
			input := r.Command
			if r.Command == "" {
				input = strings.Join(r.Paths, ", ")
			}
			denials = append(denials, runner.Denial{Tool: r.Tool, Input: input, Reason: r.Reason})
		}
	}
	if unread > 0 {
		notes = append(notes, fmt.Sprintf("%d line(s) of the guard's record %s are not lines the guard writes, and are not read", unread, path))
	}
	if past {
		notes = append(notes, fmt.Sprintf("the guard's record %s is past its bound of %d bytes; what is past it is not read", path, guardRecordMax))
	}
	return denials, notes
}

// accountKinds are the broker's ends that are the account's, each by the
// account error the run's record names it as, which the Chief sees to
// (run.AccountErrors): the key refused, a subscription account's sign-in
// refused with a 403 among them, and the quota spent. The plan's limit and a
// stale access token are none of them: each turn is the server's, the ticket
// going again, after the account's hold lifts for the limit and after the
// daemon's renewal for the token.
var accountKinds = map[string]string{broker.KindKeyRefused: "authentication_failed", broker.KindQuotaSpent: "billing_error"}

// verdict is the launcher's word on the session's end, in today's record's
// fields: the closed files changed, the marker not the session's, or the
// broker's socket taking another peer, untrusted; the broker's end, a cap as a
// Claude run's at its cap, a missing marker untrusted, a request the run's
// rules refuse stopped, whatever stop came first, so that a session that broke
// the rules is never named for its time limit, OpenAI's failures, the plan's
// limit, a stale access token, and the account's vendor; then the run's own
// stops, the session's own time limit its own end (stopOf); then the stream's
// last turn, a failed one vendor where the broker saw failures upstream
// (broker.Upstream, OpenAI not reached among them; its api_error the first by
// name, unreachable where it is the only one), and one with neither turn
// event an interrupted turn.
func verdict(res *runner.RunResult, s session, end *broker.End, t broker.Totals, by string, closed error, marker string, peer bool, spec runner.RunSpec) error {
	fail := func(endAs, format string, args ...any) error {
		res.Failed, res.End = true, endAs
		return fmt.Errorf("codex session %s: "+format, append([]any{spec.RunID}, args...)...)
	}
	switch {
	case closed != nil:
		return fail(runner.EndUntrusted, "the run's Codex folder is not as saasy wrote it: %v, so its result is refused", closed)
	case end != nil && end.Kind == broker.KindMarker, s.thread != "" && !loadedBy(marker, s.thread):
		return fail(runner.EndUntrusted, "its session-start hook left no marker of its own in %s, so the run's hooks are not proven loaded", marker)
	case peer:
		return fail(runner.EndUntrusted, "the broker refused a connection from a process other than the runtime the launcher started and named, so the runtime's proxy runs in another process; see %s", filepath.Join(spec.RunDir, broker.RecordFile))
	case end != nil && end.Kind == broker.KindTurnCap:
		res.Outcome, res.Failed, res.End = "error_max_turns", true, runner.EndSuccess
		return nil
	case end != nil && end.Kind == broker.KindDollarCap:
		res.Outcome, res.Failed, res.End = "error_max_budget_usd", true, runner.EndSuccess
		return nil
	case end != nil && slices.Contains([]string{broker.KindBody, broker.KindEncoding, broker.KindUnpriced}, end.Kind):
		return fail(runner.EndStopped, "the broker refused a request the run's rules refuse (%s: %s)", end.Kind, end.Why)
	case end != nil:
		res.APIError = end.Kind
		if named, ok := accountKinds[end.Kind]; ok {
			res.APIError = named
		}
		return fail(runner.EndVendor, "the broker ended the run (%s): %s", end.Kind, end.Why)
	case by != "" && by != "broker":
		why := "stopped at its " + spec.Limits.Timeout.String() + " time limit"
		if by == runner.EndCancelled {
			why = "cancelled"
		}
		res.Stopped = true
		return fail(by, "the session was %s; its output so far is in %s", why, spec.RunDir)
	case s.thread == "":
		return fail(runner.EndUntrusted, "the session ended without naming its thread, so it is not known to be the one started (exit status %d); see %s", res.ExitStatus, res.StderrPath)
	case s.ended == "turn.completed":
		res.Outcome, res.End, res.Failed = "success", runner.EndSuccess, res.ExitStatus != 0
		return nil
	case s.ended == "turn.failed" && len(t.Failures) > 0:
		res.Outcome, res.APIError = "turn_failed", slices.Sorted(maps.Keys(t.Failures))[0]
		return fail(runner.EndVendor, "its turn failed on OpenAI's side (%s); the broker's record is %s", res.APIError, filepath.Join(spec.RunDir, broker.RecordFile))
	case s.ended == "turn.failed":
		res.Outcome, res.Failed, res.End = "turn_failed", true, runner.EndSuccess
		return nil
	}
	res.Outcome = "interrupted"
	return fail(runner.EndVendor, "its turn was interrupted: the stream holds neither turn.completed nor turn.failed (exit status %d)", res.ExitStatus)
}

// loadedBy reports whether the marker holds the session's own ID, read as
// what a session can write: no link, no pipe, its first bytes alone.
func loadedBy(marker, session string) bool {
	raw, err := safefs.Read(marker, 256)
	return err == nil && strings.TrimSpace(string(raw)) == session
}

func (l *Launcher) grace() time.Duration {
	if l.StopGrace == 0 {
		return 20 * time.Second
	}
	return l.StopGrace
}

// temps makes the run's temp directory, short and under the machine's temp
// root as the Claude launcher's, and the runtime's own beside it.
func (l *Launcher) temps() (string, string, error) {
	root := l.tmpRoot
	if root == "" {
		var err error
		if root, err = filepath.EvalSymlinks("/tmp"); err != nil {
			return "", "", fmt.Errorf("codex launch: locating the machine's temp directory: %w", err)
		}
	}
	tmp, err := os.MkdirTemp(root, "sv-")
	if err != nil {
		return "", "", fmt.Errorf("codex launch: %w", err)
	}
	if limit := cmpInt(l.tmpLimit, 30); len(tmp) > limit {
		os.Remove(tmp)
		return "", "", fmt.Errorf("codex launch: the run's temp directory %s is past %d characters", tmp, limit)
	}
	runtimeTmp, err := os.MkdirTemp(root, "sr-")
	if err != nil {
		os.Remove(tmp)
		return "", "", fmt.Errorf("codex launch: %w", err)
	}
	return tmp, runtimeTmp, nil
}

func cmpInt(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}

func canonAll(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if real, err := policy.TrueLocation(p); err == nil {
			p = real
		}
		out = append(out, p)
	}
	return out
}

func within(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// writeNew writes a file that must not be there yet, through no link.
func writeNew(path string, content []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	return errors.Join(err, f.Close())
}

// fileEnd is the last max bytes of a file, nothing for one not read.
func fileEnd(path string, max int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > max {
		_, _ = f.Seek(-max, io.SeekEnd)
	}
	raw, _ := io.ReadAll(io.LimitReader(f, max))
	return string(raw)
}
