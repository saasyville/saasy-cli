// Package architect is `saasy architect`, which starts the project's
// Architect session: saasy's pinned copy of the harness, in the project's
// workspace, with the folders it works in and the charter's model, effort,
// and mode, handed over to by exec, as the vendor's launcher contract asks
// (the environment passed through but for saasy's own run secrets, every
// account's secret, the code-host tools' token variables by name, and those
// that would move the session's temp folder out of /tmp, its working folder the
// workspace, nothing read and nothing printed before it but warnings, one of
// them an Architect's entry below the project's threat level). Before it
// hands over it refuses what would start a session with less than its floor:
// a start from inside a session, a config at its old place, a charter that
// does not check (an Architect's entry missing, inactive, or retired among
// it), project's rules it cannot tell to be in force (a studio whose last
// commit holds some, where this machine keeps no commit it last synced the
// studio at, or keeps one whose rules do not read, or a studio whose git
// folder is refused, whatever it holds), a workspace that is not what the
// charter's commit gives, with
// the project's rules in force (its three files, and the subagents saasy
// installed there as it recorded them), a local settings file of the
// vendor's there that sets a key the floor holds to a value it does not
// allow, since a single value there outranks the shared file's, or lists an
// excluded command, which merges with them, one of saasy's own folders
// leading elsewhere, a pin that is missing or changed, a harness pointed at
// another server, and settings the pinned copy does not load whole. It passes
// no --setting-sources and no --settings, so the harness's default sources
// load the workspace's settings file and the floor in it.
package architect

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner/claudecode"
)

// Options are `saasy architect`'s flags.
type Options struct {
	// Project is the project, "" for the only one registered.
	Project string
	// RemoteControl passes the harness's remote control, the session named
	// after the project.
	RemoteControl bool
	// Resume resumes a session, Session's, or one the harness asks for when
	// Session is ""; Continue the workspace's last. Either goes through here,
	// since the harness restores neither the folders nor a settings flag.
	Resume   bool
	Session  string
	Continue bool
}

// given are the flags of opts that start a session, as they were written,
// for the warning that an attached tmux session leaves them unused.
func (o Options) given() []string {
	var flags []string
	if o.RemoteControl {
		flags = append(flags, "--remote-control")
	}
	if o.Resume {
		flags = append(flags, strings.TrimSpace("--resume "+o.Session))
	}
	if o.Continue {
		flags = append(flags, "--continue")
	}
	return flags
}

// Seams a test holds: the hand-over itself, tmux's answer whether it has a
// session and whether its pane is dead, and the folder of the machine's
// managed settings.
var (
	handOver   = execIn
	tmuxAsk    = askTmux
	managedDir = managedSettings(runtime.GOOS)
)

// tmuxTimeout bounds tmux's two answers together, whether it has a session
// and whether its pane is dead (askTmux); a test shortens it.
var tmuxTimeout = 10 * time.Second

// Start is `saasy architect`. It hands over to the harness, or to tmux, and
// returns only when it does not: each refusal names what mends it, and none
// starts or writes anything.
func Start(ctx context.Context, out *cli.Output, opts Options) error {
	if config.InSession() {
		return fmt.Errorf("saasy architect was started from inside the Architect's session or another (%s is set), which is a session already: start it from a terminal, where %s is not set. Nothing was started", config.EnvSession, config.EnvSession)
	}
	if opts.Resume && opts.Continue {
		return errors.New("--resume and --continue each say which session to start; give one")
	}
	if s := opts.Session; strings.HasPrefix(s, "-") || strings.ContainsFunc(s, cli.Unseen) {
		return fmt.Errorf("--resume %q is not a session: a session's ID or name, which opens with no dash and holds no character that does not print", s)
	}
	root, err := config.Root()
	if err != nil {
		return err
	}
	p := config.Paths{Root: root}
	at, err := config.Locate(p)
	if err != nil {
		return err
	}
	if at == p.OldConfig() {
		return fmt.Errorf("the machine's config is still at its old place, %s, and the Architect's session is launched with its own folder, %s, from which saasy run in the session reads it: run `saasy serve` or `saasy charter sync` from a terminal first, which moves it there. Nothing was started", p.OldConfig(), p.ConfigDir())
	}
	cfg, err := config.Read(p)
	if err != nil {
		return err
	}
	// saasy's own secrets (run.EnvNames: a run's, and the setup token's, the
	// publishing App's key, and the reviewer App's, which the root's start
	// took out already, so they are never named here) and every account's
	// secret the config names, whatever its server, each with its _FILE
	// variable, reach neither
	// the harness nor tmux, whose server takes its environment from the
	// client that starts it, nor any program started before them: a session
	// this start makes holds none of them, and logs in with the person's own
	// login. Said by name, never by value, at the hand-over.
	secrets := append(slices.Clone(run.EnvNames), cfg.AccountSecrets()...)
	env, dropped := withoutSecrets(os.Environ(), secrets)
	// Nor any variable of run.ToolTokenNames, the names beyond saasy's own
	// under which the code-host tools the floor denies by name document
	// reading a token or a password, none of which saasy reads: the floor
	// knows a tool by its command's words, and one spelled another way would
	// act with the person's token. Each is left out by its exact name alone,
	// so a token under any other name passes. Said in the same warning.
	env, tokens := withoutNames(env, run.ToolTokenNames)
	dropped = append(dropped, tokens...)
	if err := run.ScrubAccounts(secrets); err != nil {
		return err
	}
	for _, name := range run.ToolTokenNames {
		if err := os.Unsetenv(name); err != nil {
			return fmt.Errorf("removing %s from saasy's own environment: %w", name, err)
		}
	}
	// Nor the variables that move the session's temp folder, from the harness
	// and tmux alike: it stays the harness's own under /tmp, the folder whose
	// agent folders the floor closes, whatever this terminal names.
	env, temps := withoutTempDirs(env)
	// The credentials folder's refusals, before anything is started: no
	// session folder of any project may reach it.
	if err := charter.CheckCredentials(ctx, p, cfg); err != nil {
		return err
	}
	name, proj, err := config.ProjectFor(cfg, opts.Project)
	if err != nil {
		return err
	}
	// hand says what was left out, then hands over. A tmux session attached
	// as it is was started before this start and keeps the environment it
	// was started with: what this start left out, it left out of tmux's
	// client alone, and that is what it says there.
	hand := func(dir, path string, argv, env []string, attached string) error {
		switch {
		case len(dropped) > 0 && attached != "":
			out.Warnf("%s left out of the environment handed over to tmux: saasy's own run secrets, the accounts' secrets, and the code-host tools' token variables", strings.Join(dropped, ", "))
		case len(dropped) > 0:
			out.Warnf("%s left out of the environment handed over, so the Architect's session holds no variable of these names: saasy's own run secrets, the accounts' secrets, and the code-host tools' token variables; it logs in with your own login", strings.Join(dropped, ", "))
		}
		if len(temps) > 0 {
			out.Warnf("%s not handed over: the Architect's session's temp folder stays the harness's own under /tmp, where its floor closes every agent folder", strings.Join(temps, ", "))
		}
		if attached != "" && len(dropped)+len(temps) > 0 {
			out.Warnf("the tmux session %s is attached as it is, and keeps the environment it was started with: a session started holding a variable named above holds it still, until it is ended (`tmux kill-session -t =%s`) and started again (`saasy architect --project %s`), which hands its harness none of them", attached, attached, name)
		}
		return handOver(dir, path, argv, env)
	}

	// Inside tmux on this machine's word, when started outside it. A tmux
	// session that is there is attached as it is, unless its pane is dead: a
	// start there that ended, kept open by remain-on-exit, which attaching
	// would show again and again. One that is not there is made only once
	// every refusal below has passed out here, where it is seen, and the
	// start inside it makes them again, in the environment tmux gives it.
	var tmux string
	session := name + "-architect"
	if cfg.ArchitectTmux && os.Getenv("TMUX") == "" {
		if tmux, err = exec.LookPath("tmux"); err != nil {
			return fmt.Errorf("architect_tmux is set in the machine's config, and tmux is not on the PATH: install tmux, or set architect_tmux = false. Nothing was started")
		}
		if there, dead := tmuxAsk(ctx, tmux, session, env); there {
			if dead {
				return fmt.Errorf("the tmux session %s holds a start that ended, its pane kept open with what it said (`tmux attach-session -t =%s` shows it), and is not attached: `tmux kill-session -t =%s`, then `saasy architect --project %s`, starts again. Nothing was started", session, session, session, name)
			}
			if given := opts.given(); len(given) > 0 {
				out.Warnf("the tmux session %s is there already, and is attached as it is: %s unused", session, cli.WrittenOut(strings.Join(given, ", ")))
			}
			return hand("", tmux, []string{"tmux", "attach-session", "-t", "=" + session}, env, session)
		}
	}
	harnessEnv := passed(env, root)
	// The threat level's warning is said by the process that starts the
	// harness alone: the start out here hands over to one inside tmux, which
	// makes every refusal again and says it there.
	harness, argv, err := prepare(ctx, out, p, cfg, name, proj, opts, harnessEnv, tmux == "")
	if err != nil {
		return err
	}
	if tmux != "" {
		self, err := ownBinary()
		if err != nil {
			return err
		}
		inner := []string{self, "architect", "--root", root, "--project", name}
		if opts.RemoteControl {
			inner = append(inner, "--remote-control")
		}
		switch {
		case opts.Resume && opts.Session != "":
			inner = append(inner, "--resume="+opts.Session)
		case opts.Resume:
			inner = append(inner, "--resume")
		case opts.Continue:
			inner = append(inner, "--continue")
		}
		// The command's words after new-session's options, one argument
		// each, which tmux runs with no shell between; then, in the same
		// call, the new window's remain-on-exit set to failed, so a start that
		// refuses inside it leaves its pane open with the refusal. No -c: the
		// start inside changes into the workspace itself.
		args := []string{"tmux", "new-session", "-s", session}
		for _, word := range inner {
			args = append(args, tmuxWord(word))
		}
		return hand("", tmux, append(args, ";", "set-option", "-w", "remain-on-exit", "failed"), env, "")
	}
	return hand(p.Workspace(name), harness, argv, harnessEnv, "")
}

// tmuxWord is an argument as tmux reads it from its command line: one that
// ends in a semicolon ends a command there, so that semicolon is escaped,
// which tmux reads back as the semicolon alone.
func tmuxWord(word string) string {
	if strings.HasSuffix(word, ";") {
		return strings.TrimSuffix(word, ";") + `\;`
	}
	return word
}

// prepare makes every refusal after the config's, in the order the package's
// doc lists them, says the warnings, the threat level's where starts says
// this process starts the harness, and returns the pinned harness and the
// command line it is started with; env is the environment it is handed.
func prepare(ctx context.Context, out *cli.Output, p config.Paths, cfg *config.Config, name string, proj config.Project, opts Options, env []string, starts bool) (string, []string, error) {
	// Opened as every command that needs the Builders opens it: its commit,
	// no fetch, uncommitted changes one warning, a charter that does not
	// check refused, an [architect] it cannot start among it.
	ch, err := charter.At(p, name, proj).Open(ctx)
	if err != nil {
		return "", nil, err
	}
	if warning := ch.Warning(); warning != "" {
		out.Warnf("%s", warning)
	}
	// The opt-in that lets the daemon post the session's requests unseen,
	// said at every start, as the charter's commands say it.
	if warning := ch.Reviewer.Warning(name); warning != "" {
		out.Warnf("%s", warning)
	}
	// A missing, inactive, or retired entry the charter's check has refused;
	// one below the project's threat level is the person's choice, said once.
	if e, ok := ch.ArchitectEntry(); ok && e.Tier < ch.ThreatLevel && starts {
		out.Warnf("the Architect's entry %s is at tier %d, below the project's threat level %d (threat_level in charter.toml): the bar is an entry of tier %d or above. The session starts all the same; the choice is yours", e.Key, e.Tier, ch.ThreatLevel, ch.ThreatLevel)
	}
	state, err := ch.WorkspaceDiffers(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("the workspace of project %s cannot be compared with the charter: %w. Nothing was started", name, err)
	}
	// A file this process may not read, the harness, started as the same
	// user, may not read either.
	if bad := append(append([]string{}, state.Differs...), state.Unreadable...); len(bad) > 0 {
		return "", nil, fmt.Errorf("the workspace's files are not what the charter's commit gives on this machine (%s), and the session would start on instructions, settings, or subagents other than those saasy checked: `saasy charter sync --project %s` writes them. Nothing was started", cli.WrittenOut(strings.Join(bad, ", ")), name)
	}
	settings, err := ch.Settings(ctx)
	if err != nil {
		return "", nil, err
	}
	if state.VendorLocal != "" {
		if err := localHolds(state.VendorLocal); err != nil {
			return "", nil, err
		}
	}
	session, err := charter.SessionFolders(p, name, proj.Grants())
	if err != nil {
		return "", nil, fmt.Errorf("%w. Nothing was started", err)
	}
	folders := session.Add
	if cfg.Pin == nil {
		return "", nil, errors.New("this machine has no pinned harness, and the Architect's session runs saasy's pinned copy, the version the floor was checked against: `saasy pin set` pins it. Nothing was started")
	}
	if err := pin.VerifyClaude(p, *cfg.Pin); err != nil {
		return "", nil, fmt.Errorf("%w. Nothing was started", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", nil, fmt.Errorf("finding the home folder, whose settings the harness reads: %w", err)
	}
	workspace := p.Workspace(name)
	if err := pointedElsewhere(env, home, workspace, managedDir); err != nil {
		return "", nil, err
	}
	if err := claudecode.ProveLoad(ctx, cfg.Pin.Claude.Path, "", settings); err != nil {
		return "", nil, fmt.Errorf("the pinned harness, version %s, failed the proof that it loads the workspace's settings whole: %w. Nothing was started", cfg.Pin.Claude.Version, err)
	}

	if pin.Untested(*cfg.Pin) {
		out.Warnf("%s", pin.UntestedNotice(*cfg.Pin))
	}
	for _, dir := range session.Missing {
		out.Warnf("%s is not there, and the session is not handed it", cli.WrittenOut(dir))
	}
	for _, left := range session.LeftOut {
		out.Warnf("%s", left.Warning())
	}
	configDir, _ := lookup(env, "CLAUDE_CONFIG_DIR")
	if file, target := charter.InstructionsOutside(charter.HarnessUserDir(home, configDir), append([]string{workspace}, folders...)); file != "" {
		out.Warnf("%s", charter.InstructionsWarning(file, target))
	}

	harness := cfg.Pin.Claude.Path
	argv := []string{harness}
	for _, dir := range folders {
		argv = append(argv, "--add-dir", dir)
	}
	arch := ch.Architect
	if arch.Model != "" {
		argv = append(argv, "--model", arch.Model)
	}
	if arch.Effort != "" {
		argv = append(argv, "--effort", arch.Effort)
	}
	argv = append(argv, "--permission-mode", arch.SessionMode())
	if opts.RemoteControl {
		argv = append(argv, "--remote-control", name)
	}
	switch {
	case opts.Resume && opts.Session != "":
		argv = append(argv, "--resume", opts.Session)
	case opts.Resume:
		argv = append(argv, "--resume")
	case opts.Continue:
		argv = append(argv, "--continue")
	}
	return harness, argv, nil
}

// localHolds refuses a start while the vendor's local settings file in the
// workspace, at path, which the session loads over the shared one, sets a
// key the floor holds to a value the floor's own rule does not allow, or
// lists an excluded command (policy.LocalLifts); its starting mode is not
// judged, the launch's flag setting the mode. A local file that cannot be
// read, or is not one JSON object, is refused too, since what it lifts cannot
// be judged.
func localHolds(path string) error {
	raw, err := readBounded(path)
	var lifted []string
	if err == nil {
		lifted, err = policy.LocalLifts(raw)
	}
	if err != nil {
		return errors.New(cli.WrittenOut(fmt.Sprintf("the workspace's local settings file %s, the harness's own, which the session loads over the shared one, cannot be judged: %v. Remove it, or mend it. Nothing was started", path, err)))
	}
	if len(lifted) > 0 {
		return errors.New(cli.WrittenOut(fmt.Sprintf("the workspace's local settings file %s, the harness's own, sets %s, which the floor holds, to a value the floor does not allow, and a single value there outranks the shared file's, as a command its sandbox.excludedCommands lists runs outside the sandbox whatever the shared file says: removing each from it mends it. Nothing was started", path, strings.Join(lifted, ", "))))
	}
	return nil
}

// withoutSecrets is environ less the secrets of names, each with its _FILE
// variable: saasy's own secrets (run.EnvNames, a run's, the setup token's, and
// the publishing and reviewer Apps' keys) and every account's, with the names
// of those it left out.
func withoutSecrets(environ, names []string) (env, dropped []string) {
	for _, kv := range environ {
		if name, _, _ := strings.Cut(kv, "="); slices.Contains(names, name) || slices.Contains(names, strings.TrimSuffix(name, "_FILE")) {
			if !slices.Contains(dropped, name) {
				dropped = append(dropped, name)
			}
			continue
		}
		env = append(env, kv)
	}
	return env, dropped
}

// tempDirs are the variables that name a temp folder for the harness and the
// sandbox runtime it starts commands in: the harness takes CLAUDE_CODE_TMPDIR,
// and the runtime CLAUDE_CODE_TMPDIR, then CLAUDE_TMPDIR. With neither, the
// session's commands are handed the harness's own folder under /tmp.
var tempDirs = []string{"CLAUDE_CODE_TMPDIR", "CLAUDE_TMPDIR"}

// withoutTempDirs is environ less every variable of tempDirs, whatever it
// holds, empty or given twice, with the names of those it left out, in
// tempDirs' order.
func withoutTempDirs(environ []string) (env, dropped []string) {
	return withoutNames(environ, tempDirs)
}

// withoutNames is environ less every variable of names, by its exact name
// and no other, whatever it holds, empty or given twice, with the names of
// those it left out, in names' order.
func withoutNames(environ, names []string) (env, dropped []string) {
	found := map[string]bool{}
	for _, kv := range environ {
		if name, _, _ := strings.Cut(kv, "="); slices.Contains(names, name) {
			found[name] = true
			continue
		}
		env = append(env, kv)
	}
	for _, name := range names {
		if found[name] {
			dropped = append(dropped, name)
		}
	}
	return env, dropped
}

// passed is the environment the harness is started with: env, with
// DISABLE_UPDATES=1, which closes every update path of the vendor's CLI, and
// SAASY_HOME the config root this ran with, so saasy run in the session reads
// that root whatever --root said.
func passed(env []string, root string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "DISABLE_UPDATES=") && !strings.HasPrefix(kv, config.EnvHome+"=") {
			out = append(out, kv)
		}
	}
	return append(out, "DISABLE_UPDATES=1", config.EnvHome+"="+root)
}

// execIn replaces this process with path, in dir when it names one.
func execIn(dir, path string, argv, env []string) error {
	if dir != "" {
		if err := os.Chdir(dir); err != nil {
			return fmt.Errorf("changing into %s: %w. Nothing was started", dir, err)
		}
	}
	if err := syscall.Exec(path, argv, env); err != nil {
		return fmt.Errorf("starting %s: %w", path, err)
	}
	return nil
}

// askTmux asks tmux, started with env, whether it has the session, by its
// exact name, and then whether the session's pane, the active one of its
// current window, is dead (#{pane_dead}, tmux(1)'s format for it). The
// pane's target ends in a colon, so tmux reads the name as a session's
// alone, and never as a window's of another session. An answer tmux does not
// give is no session, and a live pane. The tests use only a stand-in for
// tmux, so try changes here by hand with a real tmux.
func askTmux(ctx context.Context, tmux, session string, env []string) (there, dead bool) {
	ctx, cancel := context.WithTimeout(ctx, tmuxTimeout)
	defer cancel()
	ask := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, tmux, args...)
		cmd.Env = env
		return cmd.Output()
	}
	if _, err := ask("has-session", "-t", "="+session); err != nil {
		return false, false
	}
	said, err := ask("display-message", "-p", "-t", "="+session+":", "#{pane_dead}")
	return true, err == nil && strings.TrimSpace(string(said)) == "1"
}

// ownBinary is this process's own executable, by its real location.
func ownBinary() (string, error) {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		return "", fmt.Errorf("finding saasy's own binary for the tmux session: %w", err)
	}
	return self, nil
}
