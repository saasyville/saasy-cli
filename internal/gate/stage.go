package gate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/safefs"
)

// The variables a gate command is given beside its toolchain's: the commit
// being judged and the commit it is judged against. A contract check uses
// them to compare the two (`buf breaking --against .git#ref=$SAASY_BASE_COMMIT`
// in a script); the checkout is a repository that holds both.
const (
	EnvCommit     = "SAASY_COMMIT"
	EnvBaseCommit = "SAASY_BASE_COMMIT"
)

// runtimeTmpEnv is the variable the sandbox runtime takes the temp directory
// of what it starts from.
const runtimeTmpEnv = "CLAUDE_CODE_TMPDIR"

// proofTimeout bounds the boundary check of a stage.
const proofTimeout = 60 * time.Second

// commandWait is how long what is started in a stage has to end once it is
// asked to, before it is killed.
const commandWait = 5 * time.Second

// canaryPrefix names the file a stage's boundary check must not be able to
// read.
const canaryPrefix = ".boundary-canary-gate-"

// stage is one checkout the gate runs one command in, with the boundary
// around it. It is named for its check: "test", each tier's "test-tier-<n>",
// "lint", "typecheck", and "contract", a gate's stages, are the branch's
// verified commit, as are a machine test's "test" and tiers; "anti-cheat",
// and "anti-cheat-tier-<n>" for each tier, the stages of a run on the base
// (RunOnBase), are the base commit with the branch's test files laid over it.
// Each has a folder, caches, a temp directory, and a boundary of its own, so
// that what one command leaves behind is never read by another: the code they
// run is the Builder's, and no verdict may be another command's to shape.
type stage struct {
	name string
	// dir is the stage's folder, <run>/gate/<name>, and checkout the
	// command's working directory inside it. scratch is the stage's short
	// folder under the machine's temp root, closed to the command; tmp, the
	// command's temp directory, and start, the empty folder the sandbox
	// runtime is started in, are inside it.
	dir, checkout       string
	scratch, tmp, start string
	// runtimeTmp is the sandbox runtime's own temp directory, in the scratch
	// folder and closed to the command both ways.
	runtimeTmp string
	removed    bool
	// settings is the sandbox's settings file for this stage.
	settings string
	pol      policy.GatePolicy
	env      []string
	// leftover is how many processes the stage's commands had left running
	// when they ended, which saasy stopped from inside the boundary; unswept
	// is why it could not, when it could not.
	leftover int
	unswept  string
	// runtime and saasy are what a command is started through: the sandbox
	// runtime, under the pinned interpreter when there is one, and saasy.
	runtime policy.Runtime
	saasy   string
	// out is the gate's output folder, timeout the limit of one command.
	out     string
	timeout time.Duration
}

// resolve finds, once per run, what every stage needs: the home directory,
// the saasy binary, the sandbox runtime, the login name.
func (r *run) resolve() error {
	if r.sandbox != "" {
		return nil
	}
	g := r.gate
	home, saasy := g.Home, g.Saasy
	var err error
	if home == "" {
		if home, err = os.UserHomeDir(); err != nil {
			return fmt.Errorf("locating the home directory: %w", err)
		}
	}
	if saasy == "" {
		if saasy, err = os.Executable(); err != nil {
			return fmt.Errorf("locating the saasy binary: %w", err)
		}
	}
	name := g.Sandbox
	sandbox := name
	if g.Node != "" {
		// Pinned: the runtime's file and its interpreter are named, and nothing
		// is looked up.
		if err := (policy.Runtime{Node: g.Node, File: name}).Check(); err != nil {
			return err
		}
	} else {
		if name == "" {
			name = "srt"
		}
		if sandbox, err = exec.LookPath(name); err != nil {
			return fmt.Errorf("%q is not on the PATH; the gate's commands run inside Anthropic's sandbox runtime (npm install -g @anthropic-ai/sandbox-runtime), and without it there is no boundary to run them in: %w", name, err)
		}
		if sandbox, err = filepath.Abs(sandbox); err != nil {
			return err
		}
	}
	login := g.User
	if login == "" {
		u, err := user.Current()
		if err != nil {
			return fmt.Errorf("finding the current user's login name: %w", err)
		}
		login = u.Username
	}
	if login == "" || strings.ContainsAny(login, "=\x00\n") {
		return fmt.Errorf("login name %q cannot be passed to a command as USER", login)
	}
	if home, err = policy.Canonical(home); err != nil {
		return err
	}
	if saasy, err = policy.Canonical(saasy); err != nil {
		return err
	}
	r.home, r.saasy, r.sandbox, r.login = home, saasy, sandbox, login
	return nil
}

// stage makes a stage and proves its boundary. It reports false when either
// failed; the failure is recorded as the stage's boundary check, and no
// command is run in a stage whose boundary was not proven.
func (r *run) stage(ctx context.Context, name, commit string, overlay []string) (*stage, bool) {
	check := CheckBoundary + "-" + name
	st, err := r.prepare(ctx, name, commit, overlay)
	if err != nil {
		r.fail(check, MendMachine, "the gate's %s checkout and its boundary could not be set up: %v. No command was run in it", name, err)
		return nil, false
	}
	report, err := st.prove(ctx, r.spec.Root, r.spec.RunID)
	res := Result{Check: check, Passed: err == nil, Detail: fmt.Sprintf("the sandbox enforces the boundary of the %s checkout; its settings are in %s", name, st.settings)}
	if err != nil {
		res.Mend = MendMachine
		res.Detail = fmt.Sprintf("%v. The gate's commands would run with less than their boundary, so none was run in the %s checkout; the sandbox's settings are in %s", err, name, st.settings)
	}
	return st, r.add(res, report).Passed
}

// prepare makes a stage's folder, checkout, temp directory, and boundary
// settings. The stage is kept for removal from the moment its folder exists.
func (r *run) prepare(ctx context.Context, name, commit string, overlay []string) (*stage, error) {
	if err := r.resolve(); err != nil {
		return nil, err
	}
	st := &stage{
		name: name, dir: filepath.Join(r.dir, name), settings: filepath.Join(r.dir, name+".sandbox.json"),
		runtime: policy.Runtime{Node: r.gate.Node, File: r.sandbox}, saasy: r.saasy, out: r.out, timeout: r.spec.Limits.CheckTimeout,
	}
	st.checkout = filepath.Join(st.dir, policy.GateCheckoutFolder)
	if err := os.Mkdir(st.dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating %s: %w", st.dir, err)
	}
	r.stages = append(r.stages, st)
	// Making the checkout is held to the limit of one check, like the
	// command that will run in it: it copies the repo's history.
	snapCtx, cancel := context.WithTimeout(ctx, st.timeout)
	err := r.spec.Repo.Snapshot(snapCtx, r.spec.Collected, commit, st.checkout, overlay)
	cancel()
	if err != nil {
		return nil, err
	}
	// A short temp directory outside the run directory, as a session has:
	// tests put sockets and deep trees under it, and a path as long as a run
	// directory's leaves them no room. It sits inside a scratch folder the
	// command cannot write, so the command cannot put a link in its place
	// and nothing can make it again once the gate has taken it away.
	root := r.gate.tmpRoot
	if root == "" {
		if root, err = filepath.EvalSymlinks("/tmp"); err != nil {
			return nil, fmt.Errorf("locating the machine's temp directory: %w", err)
		}
	}
	if st.scratch, err = os.MkdirTemp(root, "sg-"); err != nil {
		return nil, fmt.Errorf("making the stage's scratch folder: %w", err)
	}
	st.tmp, st.start = filepath.Join(st.scratch, policy.GateTmpFolder), filepath.Join(st.scratch, policy.GateStartFolder)
	// And the sandbox runtime's own temp directory, which the command can
	// neither read nor write: the runtime keeps its proxy's socket there and
	// opens it by path, outside the boundary and with the daemon's rights.
	st.runtimeTmp = filepath.Join(st.scratch, policy.GateRuntimeFolder)
	for _, dir := range []string{st.tmp, st.start, st.runtimeTmp} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return nil, fmt.Errorf("making %s: %w", dir, err)
		}
	}
	// With Apple's build tools on, Foundation's home of the stage's own, made
	// new in the stage's folder, which goes aside and is removed with it: the
	// user's home, Foundation's otherwise, is closed to the commands.
	var home string
	if r.spec.Apple.On() {
		home = filepath.Join(st.dir, policy.FoundationHomeFolder)
		if err := os.Mkdir(home, 0o700); err != nil {
			return nil, fmt.Errorf("making Foundation's home of the stage, for Apple's build tools: %w", err)
		}
	}

	// The preset's {run} is the stage's folder: the caches a toolchain is
	// pointed at are made new for this stage and are never a session's.
	preset, err := r.spec.Preset.Expand(policy.Vars{Home: r.home, Run: st.dir, Clone: st.checkout, Cache: r.spec.Cache})
	if err != nil {
		return nil, err
	}
	if err := runner.CheckEnv("preset "+preset.Name, preset.Env); err != nil {
		return nil, err
	}
	// Before any of the preset's paths is created or resolved: none may lie
	// in the checkout, where a link the branch committed would decide where
	// it leads.
	if err := preset.OutsideClone(st.checkout); err != nil {
		return nil, err
	}
	for _, dir := range preset.WritePaths {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("creating %s: %w", dir, err)
		}
	}
	for _, list := range [][]string{preset.ReadPaths, preset.WritePaths} {
		for i := range list {
			if list[i], err = policy.Canonical(list[i]); err != nil {
				return nil, err
			}
		}
	}
	st.pol = policy.GatePolicy{
		Home: r.home, Root: r.spec.Root, RunDir: r.spec.RunDir,
		Stage: st.dir, Checkout: st.checkout, Scratch: st.scratch, Tmp: st.tmp,
		Preset: preset, DenyRead: r.spec.DenyRead, Credentials: r.spec.Credentials, Saasy: r.saasy,
		Apple: r.spec.Apple, FoundationHome: home,
	}
	confinement, err := policy.ConfineGate(st.pol)
	if err != nil {
		return nil, err
	}
	// A stage whose boundary opens Apple's build tools' folders says so, and
	// what it weakens, every time, naming its Foundation's home.
	if r.spec.Apple.On() {
		slog.Warn(r.spec.Apple.Warning(), "run", r.spec.RunID, "stage", name, "foundation_home", home)
	}
	settings, err := policy.SandboxRuntimeSettings(confinement)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(st.settings, settings, 0o600); err != nil {
		return nil, fmt.Errorf("writing %s: %w", st.settings, err)
	}
	st.env = runner.EnvList(r.environment(ctx, preset, st.tmp, st.runtimeTmp, home))
	return st, nil
}

// environment is a gate command's whole environment, built from nothing as a
// session's is: the base three, the preset's toolchain variables, the
// Builder's declared extras, git held to no config of the user's, and what
// the gate fixes, Foundation's home among it where home is set. Nothing saasy
// was started with reaches a command: no GH_TOKEN, no vendor login, no agent
// socket.
func (r *run) environment(ctx context.Context, preset policy.Preset, tmp, runtimeTmp, home string) map[string]string {
	env := runner.BaseEnv()
	env["PATH"] = runner.AbsolutePath(env["PATH"])
	for k, v := range preset.Env {
		env[k] = v
	}
	for k, v := range r.spec.ExtraEnv {
		env[k] = v
	}
	for k, v := range runner.GitEnv() {
		env[k] = v
	}
	env["HOME"] = r.home
	env["USER"] = r.login
	// With Apple's build tools on, Foundation takes its home from the stage's
	// own folder in place of the user's, HOME left as it is.
	if home != "" {
		env[policy.FoundationHomeEnv] = home
	}
	// This environment is the sandbox runtime's, which hands it on to the
	// command with one change: TMPDIR becomes the value of CLAUDE_CODE_TMPDIR,
	// or else /tmp/claude, a folder every sandboxed program on the machine
	// would share and which this boundary closes. So TMPDIR here is the
	// runtime's own temp directory, which the command can neither read nor
	// write, and CLAUDE_CODE_TMPDIR the stage's, which the command gets as its
	// TMPDIR. The two must never be one folder: the runtime keeps its proxy's
	// socket in its own and opens it by path.
	env["TMPDIR"] = runtimeTmp
	env[runtimeTmpEnv] = tmp
	env[EnvCommit] = r.spec.Collected.Tip
	env[EnvBaseCommit] = r.spec.Collected.Branch.Base
	if r.spec.AuthorName != "" {
		env["GIT_AUTHOR_NAME"], env["GIT_COMMITTER_NAME"] = r.spec.AuthorName, r.spec.AuthorName
		env["GIT_AUTHOR_EMAIL"], env["GIT_COMMITTER_EMAIL"] = r.spec.AuthorEmail, r.spec.AuthorEmail
	}
	find := r.gate.ToolDir
	if find == nil {
		find = runner.DeveloperBin
	}
	if dir, err := find(ctx); err != nil {
		slog.Warn("the gate keeps macOS's stand-in developer tools on its PATH; git and make will print lookup errors inside the sandbox", "run", r.spec.RunID, "error", err)
	} else {
		env["PATH"] = runner.PathAheadOfShims(env["PATH"], dir)
	}
	return env
}

// command builds the process that runs argv inside the stage's boundary, in
// a process group of its own so that everything it started and left in the
// group is stopped with it.
//
// The sandbox runtime is started in a folder the gate made, which is empty
// and which nothing inside the boundary can write: the runtime runs with the
// daemon's rights, outside the boundary it sets up, and is given no folder
// of the Builder's files, and none the Builder's code can fill, to start in.
// What runs inside changes into the checkout itself (Exec).
func (st *stage) command(ctx context.Context, argv ...string) *exec.Cmd {
	name, args := st.runtime.Command(st.settings, argv)
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = st.start
	cmd.Env = st.env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Stopped by a signal a process can act on, not by a kill: saasy inside
	// the boundary ends the command itself and stops what it left running
	// before it goes (Exec). What is still there a moment later is killed by
	// whoever started the command (policy.StopGroup).
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = commandWait
	return cmd
}

// prove shows that the sandbox enforces the stage's boundary before any
// command runs in it: saasy is started once inside, with the stage's own
// settings, and tries what must be refused. It returns the check's report,
// for the output file.
func (st *stage) prove(ctx context.Context, root, runID string) (string, error) {
	canary := filepath.Join(root, canaryPrefix+runID+"-"+st.name)
	defer os.Remove(canary)
	if err := os.WriteFile(canary, []byte("a gate command must not be able to read this file\n"), 0o600); err != nil {
		return "", fmt.Errorf("writing the boundary check's canary: %w", err)
	}
	test, err := st.pol.SelfTest(canary)
	if err != nil {
		return "", err
	}
	marked, err := policy.MarkRuntimeTmp(st.runtimeTmp)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, proofTimeout)
	defer cancel()
	cmd := st.command(ctx, append([]string{st.saasy, policy.CheckCommand}, test.Args()...)...)
	out := &bounded{max: 1 << 20}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("starting the boundary check: %w", err)
	}
	defer func() { policy.StopGroup(cmd.Process.Pid, time.Now()) }()
	werr := cmd.Wait()
	report := out.String()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return report, fmt.Errorf("the boundary check did not finish in %s", proofTimeout)
	case werr != nil && !errors.As(werr, &exit):
		return report, fmt.Errorf("running the boundary check: %w", werr)
	}
	if err := policy.CheckReport(report, test.Expected()); err != nil {
		return report, err
	}
	if werr != nil {
		return report, fmt.Errorf("the boundary check exited %d", exit.ExitCode())
	}
	// And from outside: the runtime did keep its own files in the folder the
	// command cannot touch.
	if err := policy.RuntimeTmpUsed(st.runtimeTmp, marked); err != nil {
		return report, err
	}
	return report, nil
}

// remove takes a stage's temp directory away, and its folder unless it is to
// be kept. It is called when the stage's command has ended, and again when
// the run ends for a stage that was left.
//
// By then saasy inside the boundary has stopped what the command left
// running there, and the command's process group has been killed. Where that
// sweep could not be made, or a process got past it, the process is still
// running inside its boundary and can still write the checkout and the temp
// directory, so the folders are taken out of its reach all the same. The stage's
// folder and its scratch folder, neither of which the boundary lets a
// command write or replace, are moved into a folder of the gate's own: at
// their new paths none of the boundary's rules matches them, nothing is
// written there again, and the old paths cannot be made anew. Then they are
// deleted, with read-only folders made writable and no link followed
// (safefs.RemoveTree).
//
// It returns what could not be removed, for the report: a folder left
// behind is the Chief's to know of.
func (st *stage) remove(keep bool) []string {
	if st.removed {
		return nil
	}
	st.removed = true
	var left []string
	discard := func(dir string) {
		if dir == "" {
			return
		}
		if err := safefs.RemoveTree(dir); err != nil {
			slog.Warn("a gate folder was not fully removed", "path", dir, "error", err)
			left = append(left, fmt.Sprintf("%s (%v)", dir, err))
		}
	}
	// away renames a folder to another name in its own parent, which is
	// always possible where a move across volumes is not, and deletes it
	// under the new name: at that name no rule of the boundary matches it,
	// and the old name cannot be made again, since the boundary lets no
	// command write the parent.
	away := func(dir string) {
		if dir == "" {
			return
		}
		moved := filepath.Join(filepath.Dir(dir), ".removed-"+filepath.Base(dir))
		if err := os.Rename(dir, moved); err != nil {
			// Nothing was moved: deleted in place, which is held to an end
			// even if a process is still writing there (RemoveTree).
			discard(dir)
			return
		}
		discard(moved)
	}
	aside := filepath.Join(filepath.Dir(st.dir), ".removed-"+st.name)
	if err := os.Mkdir(aside, 0o700); err != nil {
		if !keep {
			away(st.dir)
		}
		away(st.scratch)
		return left
	}
	// A stage that is kept stays where it is, for a person to look at; its
	// scratch folder goes all the same, and by the same way out.
	if !keep {
		if err := os.Rename(st.dir, filepath.Join(aside, "stage")); err != nil {
			away(st.dir)
		}
	}
	// The scratch folder is on another volume than the run directory on some
	// machines; there it is renamed beside itself instead.
	if st.scratch != "" && os.Rename(st.scratch, filepath.Join(aside, "scratch")) != nil {
		away(st.scratch)
	}
	discard(aside)
	return left
}

// bounded is a buffer that keeps the first max bytes written to it and drops
// the rest. The buffer is a field and not embedded: os/exec copies a pipe
// with io.Copy, which takes a ReadFrom where the writer has one, and the
// buffer's own would read the whole stream past Write and its bound.
type bounded struct {
	buf bytes.Buffer
	max int
}

func (b *bounded) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (b *bounded) String() string { return b.buf.String() }
