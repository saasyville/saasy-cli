package credentials

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
)

// ClaudeHosts are the hosts Claude Code's sign-in and sign-out may reach: the
// ones its sign-in inside the sandbox runtime was seen to reach, the model
// API, claude.ai, where the browser signs in, and the platform's login
// server. The sign-out's own were not watched; it is given the same.
var ClaudeHosts = []string{"api.anthropic.com", "claude.ai", "platform.claude.com"}

// SignInDue is how long after a recorded sign-in saasy warns that a
// subscription account needs another: the login's refresh token ends about
// four weeks after a sign-in, and its renewals do not move that end.
const SignInDue = 25 * 24 * time.Hour

// claudePath is the PATH of Claude Code's sign-in and sign-out: the system's
// own folders, and nothing of the user's.
const claudePath = "/usr/bin:/bin:/usr/sbin:/sbin"

// ClaudeBoundary runs the pinned Claude Code for `saasy login claude`: inside
// the sandbox runtime, in a boundary that closes every root a session's
// closes, the user's home, the config root, and the credentials folder among
// them, and opens the account's folder, whole for a sign-in
// (policy.ClaudeSignIn) and by its login's names for a sign-out
// (policy.ClaudeSignOut), the CLI's own folder to read, and a temporary folder
// of its own, reaching ClaudeHosts alone; started in an empty folder of its
// own, with the environment claudeEnv gives and nothing of saasy's, and the
// user's terminal as its standard streams, so that the sign-in's address and
// prompt show. Where that terminal is saasy's own and saasy holds its
// foreground, the sign-in's runtime is started in the terminal's foreground,
// since the sign-in reads the pasted code there and sets the terminal's mode,
// which stops a background process, and the foreground is saasy's again once
// it ends. The sign-out reads nothing: its standard input is none, and it
// runs in a session of its own, with no controlling terminal, so that the
// terminal's job control cannot stop it, whatever it writes to the terminal
// or sets there, and a Ctrl-C at the terminal reaches saasy alone, whose stop
// ends it as one group (command), and not the runtime, which would pass it on
// to the CLI and exit 0 as if the sign-out had ended well; its output still
// reaches the terminal. The runtime refuses the keychain's write, so Claude
// Code keeps the login in the folder's login file. Claude is the pinned CLI and
// Home, Root, and Credentials the user's home, the config root, and the
// credentials folder, each at its true location (policy.TrueLocation); User
// is the user's login name.
type ClaudeBoundary struct {
	Claude                  string
	Runtime                 policy.Runtime
	Home, Root, Credentials string
	User                    string
	Stdin                   io.Reader
	Stdout, Stderr          io.Writer
	// tmpRoot is where the scratch folder is made: the machine's temp root,
	// /tmp at its true location, where it is empty; a test sets another.
	tmpRoot string
}

// The scratch folder's name begins with scratchPrefix, and the folders in it
// are siblings: the runtime's own temp folder, the CLI's, and the empty
// folder the CLI is started in.
const (
	scratchPrefix  = "sl-"
	scratchRuntime = "rt"
	scratchTmp     = "tmp"
	scratchStart   = "start"
)

// SignIn is ClaudeSignIn.SignIn: `claude auth login` into the folder.
func (b ClaudeBoundary) SignIn(ctx context.Context, folder string) error {
	return b.run(ctx, folder, true, "auth", "login")
}

// SignOut is ClaudeSignIn.SignOut: `claude auth logout` of the folder.
func (b ClaudeBoundary) SignOut(ctx context.Context, folder string) error {
	return b.run(ctx, folder, false, "auth", "logout")
}

// run starts the CLI with args and CLAUDE_CONFIG_DIR folder: under the umask
// 077, so that what it writes in the folder is held to the folder's modes, the
// umask being the process's and `saasy login` starting nothing else
// meanwhile; a process group of its own stopped as one when ctx ends, a
// signal to saasy among what ends it, and killed after loginStopBound; the
// sign-out's in a session of its own, in the terminal's foreground where
// command puts a sign-in there and the foreground given back to saasy's group
// once it ends; and every process of the group left, a descendant that
// outlived the runtime among them, ended before it returns (endGroup).
func (b ClaudeBoundary) run(ctx context.Context, folder string, signIn bool, args ...string) error {
	cmd, done, err := b.command(ctx, folder, signIn, args)
	if err != nil {
		return err
	}
	defer done()
	defer syscall.Umask(syscall.Umask(0o077))
	err = cmd.Start()
	if err == nil {
		err = cmd.Wait()
	}
	if cmd.SysProcAttr.Foreground {
		err = errors.Join(err, takeForeground(cmd.SysProcAttr.Ctty))
	}
	if cmd.Process == nil {
		return err
	}
	return errors.Join(err, endGroup(cmd.Process.Pid, ctx.Err() != nil))
}

// loginStopBound is how long a login's processes are given to end once they
// are told to stop, before they are killed.
var loginStopBound = 10 * time.Second

// endGroup ends every process left of the group pgid: told to stop, then
// killed once loginStopBound has passed, or killed at once when the login
// was stopped, and waited for within loginStopBound each time.
func endGroup(pgid int, stopped bool) error {
	signals := []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL}
	if stopped {
		signals = signals[1:]
	}
	for _, sig := range signals {
		if errors.Is(syscall.Kill(-pgid, sig), syscall.ESRCH) {
			return nil
		}
		for end := time.Now().Add(loginStopBound); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
				return nil
			}
		}
	}
	return fmt.Errorf("the login's processes, group %d, were still there %s after they were killed", pgid, loginStopBound)
}

// foreground is the descriptor of the terminal r is, where it is this
// process's controlling terminal and this process's group holds its
// foreground, as a shell gives the command it runs; -1 otherwise. A variable,
// for a test with no terminal to stand one in.
var foreground = func(r io.Reader) int {
	f, ok := r.(*os.File)
	if !ok {
		return -1
	}
	fd := int(f.Fd())
	if group, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP); err != nil || group != syscall.Getpgrp() {
		return -1
	}
	return fd
}

// takeForeground gives the terminal fd's foreground back to this process's
// group. A process of a background group that sets the foreground is stopped
// by SIGTTOU unless it ignores the signal, so SIGTTOU is ignored first, and
// it stays ignored for the rest of the process: Go has no way back to the
// disposition it found, since signal.Reset does not undo an ignore and
// signal.Ignored does not see one the process inherited. Only the sign-in
// runs in the foreground, the last program `saasy login claude` starts, the
// sign-out before it in a session of its own, so none inherits the ignore.
func takeForeground(fd int) error {
	signal.Ignore(syscall.SIGTTOU)
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, syscall.Getpgrp()); err != nil {
		return fmt.Errorf("the terminal's foreground could not be given back to saasy: %w", err)
	}
	return nil
}

// command is the pinned CLI with args inside the runtime, and what removes
// its scratch folder after it, saying where it could not: a short folder of
// its own under the machine's temp root (tmpRoot), 0700, as the gate's,
// since the runtime binds its proxy's socket in its own temp folder and
// macOS gives a socket's path 104 bytes. It holds the runtime's settings
// (0600), and three folders side by side: the runtime's own, rt/, which the
// CLI can neither read nor write, tmp/, the CLI's temporary folder, and
// start/, the empty folder it is started in. The sign-in is a group of its
// own, in the terminal's foreground where saasy holds it; the sign-out a
// session of its own, with no terminal and no input.
func (b ClaudeBoundary) command(ctx context.Context, folder string, signIn bool, args []string) (*exec.Cmd, func(), error) {
	folder, err := policy.TrueLocation(folder)
	if err != nil {
		return nil, nil, err
	}
	root := b.tmpRoot
	if root == "" {
		if root, err = filepath.EvalSymlinks("/tmp"); err != nil {
			return nil, nil, fmt.Errorf("locating the machine's temp root: %w", err)
		}
	}
	made, err := os.MkdirTemp(root, scratchPrefix)
	if err != nil {
		return nil, nil, err
	}
	done := func() {
		if err := os.RemoveAll(made); err != nil {
			slog.Warn("the sign-in's scratch folder was not fully removed: remove it by hand", "folder", made, "error", err)
		}
	}
	dir, err := policy.TrueLocation(made)
	if err == nil {
		err = os.Chmod(dir, 0o700)
	}
	own, tmp, start := filepath.Join(dir, scratchRuntime), filepath.Join(dir, scratchTmp), filepath.Join(dir, scratchStart)
	for _, sub := range []string{own, tmp, start} {
		if err == nil {
			err = os.Mkdir(sub, 0o700)
		}
	}
	confine := policy.ClaudeSignOut
	if signIn {
		confine = policy.ClaudeSignIn
	}
	var settings []byte
	if err == nil {
		settings, err = policy.SandboxRuntimeSettings(confine(b.Home, b.Root, b.Credentials, folder, filepath.Dir(b.Claude), tmp, start, ClaudeHosts))
	}
	file := filepath.Join(dir, "settings.json")
	if err == nil {
		err = os.WriteFile(file, settings, 0o600)
	}
	if err == nil {
		err = os.Chmod(file, 0o600)
	}
	if err != nil {
		done()
		return nil, nil, err
	}
	name, argv := b.Runtime.Command(file, append([]string{b.Claude}, args...))
	cmd := exec.CommandContext(ctx, name, argv...)
	cmd.Dir = start
	for k, v := range b.claudeEnv(folder, own, tmp) {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	sort.Strings(cmd.Env)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = b.Stdin, b.Stdout, b.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	switch fd := foreground(b.Stdin); {
	case !signIn:
		// The sign-out, its session's leader and its group's (ClaudeBoundary).
		cmd.Stdin, cmd.SysProcAttr = nil, &syscall.SysProcAttr{Setsid: true}
	case fd >= 0:
		// A group of its own too, in the terminal's foreground.
		cmd.SysProcAttr = &syscall.SysProcAttr{Foreground: true, Ctty: fd}
	}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = loginStopBound
	return cmd, done, nil
}

// claudeEnv is the whole environment of the sign-in and the sign-out: the
// account's folder as Claude Code's config folder, the user's home and name,
// a PATH of the system's folders, the terminal's language and type, the
// updater and nonessential traffic off, and bash as the command shell. It is
// the runtime's, which hands it on with TMPDIR made CLAUDE_CODE_TMPDIR's
// value: TMPDIR here is the runtime's own folder, own, which the CLI can
// neither read nor write, and CLAUDE_CODE_TMPDIR the CLI's, tmp, its sibling,
// so that inside the boundary both name tmp.
func (b ClaudeBoundary) claudeEnv(folder, own, tmp string) map[string]string {
	return map[string]string{
		"CLAUDE_CONFIG_DIR": folder, "HOME": b.Home, "USER": b.User, "PATH": claudePath,
		"LANG": cmp.Or(os.Getenv("LANG"), "en_US.UTF-8"), "TERM": cmp.Or(os.Getenv("TERM"), "xterm-256color"),
		"TMPDIR": own, "CLAUDE_CODE_TMPDIR": tmp,
		"DISABLE_AUTOUPDATER": "1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1", "CLAUDE_CODE_SHELL": "bash",
	}
}

// ClaudeSignIn signs a subscription account's folder in, and out, by Claude
// Code's own sign-in and sign-out (ClaudeBoundary), and records beside the
// folder when a sign-in finished (RecordSignIn). It never opens, reads,
// copies, or writes the login: the folder's login file is looked at by its
// entry alone (os.Lstat), and the time file holds a time and nothing else.
type ClaudeSignIn struct {
	Paths   config.Paths
	Account string
	// SignIn and SignOut run the pinned CLI's `auth login` and `auth logout`
	// with CLAUDE_CONFIG_DIR the folder given (ClaudeBoundary); a test stands in
	// for both.
	SignIn, SignOut func(ctx context.Context, folder string) error
	Now             func() time.Time
	// Say tells the person what is under way, and Warn what went wrong while
	// the command went on.
	Say, Warn func(string)
}

// SignInDone is a sign-in's result: the account, its folder and the login
// file's path in it, whether the folder's earlier login was signed out
// before the sign-in and, where its sign-out failed, why, the time recorded,
// and the day by which to sign in again, SignInDue after it.
type SignInDone struct {
	Account       string    `json:"account"`
	Folder        string    `json:"folder"`
	Login         string    `json:"login_path"`
	SignedOut     bool      `json:"signed_out"`
	SignOutFailed string    `json:"sign_out_failed,omitempty"`
	SignedIn      time.Time `json:"signed_in"`
	AgainBy       string    `json:"sign_in_again_by"`
}

// Removal is a removal's result: the account, its folder and the files of
// its sign-in and sign-out times, each removed, and whether the folder was
// signed out first, which one that held no login file is not.
type Removal struct {
	Account     string `json:"account"`
	Folder      string `json:"folder"`
	TimeFile    string `json:"sign_in_time_file"`
	SignOutFile string `json:"sign_out_time_file"`
	SignedOut   bool   `json:"signed_out"`
}

// Login signs the account's folder in, the monthly sign-in being the usual
// one, holding the account's lock alone from before the folder is touched to
// its end (lock), so that no run on the account starts meanwhile and none is
// going: the sign-out ends the login a live run uses. The folder is made, and
// the folders above it, where it is not there (MakeLoginFolder). Where it
// holds its login file, a plain file by its entry alone, as Remove judges it,
// that login is signed out first (SignOut), so that a sign-in ends the one
// before instead of leaving it live on the Claude account. A sign-out that
// succeeds is recorded (signedOut); one saasy was stopped during, as the
// person's Ctrl-C at the terminal stops it, ends the command with no sign-in;
// any other that fails is said, the earlier login perhaps live on the account
// until it ends or is removed by hand on claude.ai, and the sign-in goes on,
// so that a dead login never keeps out the sign-in that mends it. Once the
// CLI has ended well and the folder holds its login file, a plain file and no
// link, whose entry is not the one it held as the sign-in started (changed),
// the time is recorded beside the folder and the sign-out's taken away: the
// CLI ends well too when a Ctrl-C stops the browser's wait, the runtime
// exiting 0. A sign-in that fails, or leaves no login file or the one it
// found, records none, and says what the folder is left with by its login
// file: the time recorded before where it holds one, and no login until a
// sign-in succeeds where it holds none.
func (c ClaudeSignIn) Login(ctx context.Context, busy func() error) (SignInDone, error) {
	release, err := c.lock(busy)
	if err != nil {
		return SignInDone{}, err
	}
	defer release()
	folder, err := MakeLoginFolder(c.Paths, c.Account)
	if err != nil {
		return SignInDone{}, err
	}
	done := SignInDone{Account: c.Account, Folder: folder, Login: filepath.Join(folder, policy.LoginFiles[0])}
	if holdsLogin(folder) {
		c.Say(fmt.Sprintf("the folder %s holds a login: Claude Code's sign-out ends it first", folder))
		switch err := c.SignOut(ctx, folder); {
		case stopped(ctx, err):
			return SignInDone{}, fmt.Errorf("Claude Code's sign-out of the folder %s was stopped (%v), so no sign-in was started, and its earlier login may or may not have been ended: run `saasy login claude %s` again to sign the account in", folder, err, c.Account)
		case err != nil:
			done.SignOutFailed = err.Error()
			c.Warn(fmt.Sprintf("Claude Code's sign-out of the folder %s did not succeed (%v), so its earlier login may stay live on the Claude account until it ends or you remove it on claude.ai (Settings > Account); the sign-in goes on", folder, err))
		default:
			done.SignedOut = true
			c.signedOut(folder)
		}
	}
	// What a sign-in that records no time says of the login it leaves, by
	// what the folder holds.
	left := func() string {
		if holdsLogin(folder) {
			return c.kept()
		}
		return fmt.Sprintf("; the folder holds no login file now, so account %s has no login until a sign-in succeeds: run `saasy login claude %s` again", c.Account, c.Account)
	}
	before, _ := os.Lstat(done.Login)
	c.Say(fmt.Sprintf("Claude Code's sign-in into %s starts: open the address it prints in your browser, and sign in with the Claude account that account %s's Builders run on; the browser may ask for claude.ai's own sign-in first", folder, c.Account))
	if err := c.SignIn(ctx, folder); err != nil {
		return SignInDone{}, fmt.Errorf("Claude Code's sign-in into the folder %s did not succeed (%v), so no sign-in time was recorded%s", folder, err, left())
	}
	switch after, err := os.Lstat(done.Login); {
	case err != nil || !after.Mode().IsRegular():
		return SignInDone{}, fmt.Errorf("Claude Code's sign-in ended, and the folder %s holds no %s as a plain file, so its login is not in the folder; no sign-in time was recorded%s", folder, policy.LoginFiles[0], left())
	case !changed(before, after):
		return SignInDone{}, fmt.Errorf("Claude Code's sign-in ended, and the folder %s's %s is the one it held as the sign-in started, so no sign-in was seen to finish, as when it is stopped; no sign-in time was recorded%s", folder, policy.LoginFiles[0], left())
	}
	at := c.Now().UTC().Truncate(time.Second)
	if err := RecordSignIn(c.Paths, c.Account, at); err != nil {
		return SignInDone{}, fmt.Errorf("the folder %s is signed in, and its sign-in time could not be written beside it (%v), so the time recorded was not updated%s: run this again", folder, err, c.kept())
	}
	if err := os.Remove(c.Paths.SignedOut(c.Account)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		c.Warn(fmt.Sprintf("the folder %s is signed in, and the time of its earlier sign-out, %s, could not be removed (%v): remove it yourself", folder, c.Paths.SignedOut(c.Account), err))
	}
	done.SignedIn, done.AgainBy = at, at.Add(SignInDue).Format(time.DateOnly)
	return done, nil
}

// changed reports whether the login file's entry after a sign-in, a plain
// file, is not the one before it, nil where there was none: another file, or
// its size or modification time moved, looked at and never opened.
func changed(before, after fs.FileInfo) bool {
	return before == nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime())
}

// lock takes the account's lock alone for a sign-in or a removal
// (LockAccount), before the account's folder is touched, and, holding it,
// asks busy for the runs on the account that are going, by their run locks,
// every time: a run shares the account's lock only from before its claim
// until its launch returns, its gate and its end still to come, and a run of
// a saasy from before the lock shares none, so a free lock does not show
// that no run is going. A run busy finds refuses the command, named, the lock
// let go; where a run or another sign-in or removal holds the account's lock
// and busy finds none, its holder is said as either.
func (c ClaudeSignIn) lock(busy func() error) (func(), error) {
	release, err := LockAccount(c.Paths, c.Account)
	switch {
	case errors.Is(err, ErrAccountLocked):
		if err := busy(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("account %s's lock %s is held, by a run on the account that has not yet claimed its ticket or by another sign-in or removal of it, so nothing was signed out or in: run this again once it has ended", c.Account, c.Paths.LoginLock(c.Account))
	case err != nil:
		return nil, err
	}
	if err := busy(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// signedOut records a sign-out that succeeded: the time recorded with the
// login it ended removed, and the sign-out's own written beside the folder
// (config.Paths.SignedOut), each said where it could not be; a login file the
// sign-out left in the folder is said too.
func (c ClaudeSignIn) signedOut(folder string) {
	if err := os.Remove(c.Paths.SignedIn(c.Account)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		c.Warn(fmt.Sprintf("the folder %s was signed out, and its sign-in time %s could not be removed (%v); the sign-in goes on, and one that succeeds writes the time again", folder, c.Paths.SignedIn(c.Account), err))
	}
	if err := writeTime(c.Paths.SignedOut(c.Account), c.Now()); err != nil {
		c.Warn(fmt.Sprintf("the folder %s was signed out, and the time of its sign-out could not be written beside it (%v); the sign-in goes on", folder, err))
	}
	if holdsLogin(folder) {
		c.Warn(fmt.Sprintf("Claude Code's sign-out of the folder %s ended well and left its %s there, so whether its earlier login was ended is not known; the sign-in goes on", folder, policy.LoginFiles[0]))
	}
}

// stopped reports whether a sign-out that did not succeed, err, was saasy's
// stop, ctx ended, as a Ctrl-C at the terminal ends it, the sign-out being
// in a session of its own: the person's stop, and not a sign-out that
// failed. The CLI's own exit tells nothing of it: the runtime exits 0 once a
// signal has ended what it started.
func stopped(ctx context.Context, err error) bool {
	return err != nil && ctx.Err() != nil
}

// holdsLogin reports whether the account's folder holds its login file as a
// plain file, by its entry alone: the file is never opened.
func holdsLogin(folder string) bool {
	info, err := os.Lstat(filepath.Join(folder, policy.LoginFiles[0]))
	return err == nil && info.Mode().IsRegular()
}

// kept says the sign-in time recorded, which a sign-in whose time was not
// written leaves as it was.
func (c ClaudeSignIn) kept() string {
	at, err := SignedIn(c.Paths, c.Account)
	switch {
	case err != nil:
		return "; the one recorded could not be read (" + err.Error() + ")"
	case at.IsZero():
		return "; none is recorded"
	}
	return "; the one recorded before, " + at.Format(time.RFC3339) + ", stays"
}

// Remove signs the account's folder out and removes it and its sign-in time,
// holding the account's lock alone from before the folder is touched to its
// end, as Login does (lock). A folder that holds no login file has nothing
// to sign out and is removed; a sign-out that fails, or that saasy was
// stopped during (stopped), keeps the folder and its time as they were, and a
// folder that cannot be removed whole keeps what is left of it and its time.
// The time of an earlier sign-out goes with the sign-in's; the lock stays, a
// file any holder may have open. No message names anything in the folder,
// where a session may have left any name.
func (c ClaudeSignIn) Remove(ctx context.Context, busy func() error) (Removal, error) {
	release, err := c.lock(busy)
	if err != nil {
		return Removal{}, err
	}
	defer release()
	r := Removal{Account: c.Account, Folder: c.Paths.Login(c.Account), TimeFile: c.Paths.SignedIn(c.Account), SignOutFile: c.Paths.SignedOut(c.Account)}
	info, err := os.Lstat(r.Folder)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Removal{}, fmt.Errorf("account %s has no folder on this machine, %s, so nothing was signed out or removed", c.Account, r.Folder)
	case err != nil:
		return Removal{}, err
	case !info.IsDir():
		return Removal{}, fmt.Errorf("account %s's folder %s is not a folder at its own place (a link is not taken), so nothing was signed out or removed: a person looks at it", c.Account, r.Folder)
	}
	did := "held no login file to sign out"
	if holdsLogin(r.Folder) {
		switch err := c.SignOut(ctx, r.Folder); {
		case stopped(ctx, err):
			return Removal{}, fmt.Errorf("Claude Code's sign-out of the folder %s was stopped (%v), so the folder and its sign-in time are kept as they were, and its login may or may not have been ended: run `saasy login claude %s --remove` again", r.Folder, err, c.Account)
		case err != nil:
			return Removal{}, fmt.Errorf("Claude Code's sign-out of the folder %s did not succeed (%v), so the folder and its sign-in time are kept as they were: run `saasy login claude %s --remove` again once Anthropic can be reached", r.Folder, err, c.Account)
		}
		r.SignedOut, did = true, "was signed out"
	}
	if err := os.RemoveAll(r.Folder); err != nil {
		return Removal{}, fmt.Errorf("account %s's folder %s %s, and could not be removed whole (%s): what is left of it is kept, and so is its sign-in time; take out what is left in it, and run this again", c.Account, r.Folder, did, causeOnly(err))
	}
	for _, file := range []string{r.TimeFile, r.SignOutFile} {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Removal{}, fmt.Errorf("account %s's folder %s and was removed, and %s could not be (%w): remove it yourself", c.Account, did, file, err)
		}
	}
	return r, nil
}

// causeOnly is the system's cause of err without the path it names, which
// may be a name a session left in the account's folder.
func causeOnly(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return "for a cause not printed here, since it may name what is in the folder"
}

// MakeLoginFolder makes the subscription account's folder and the folder its
// times are written in, and each folder from saasy's root down to them, 0700,
// where it is not there (makeOwnFolders), and returns the account's.
func MakeLoginFolder(p config.Paths, account string) (string, error) {
	for _, dir := range []string{p.Login(account), filepath.Dir(p.SignedIn(account)), filepath.Dir(p.SignedOut(account))} {
		if err := makeOwnFolders(p.Root, dir); err != nil {
			return "", err
		}
	}
	return p.Login(account), nil
}

// makeOwnFolders makes each folder below saasy's root down to dir as
// makeOwnFolder makes one, so that a path moved deeper under the root needs
// no other change.
func makeOwnFolders(root, dir string) error {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return fmt.Errorf("%s is not a folder under saasy's root %s", dir, root)
	}
	at := root
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		at = filepath.Join(at, name)
		if err := makeOwnFolder(at); err != nil {
			return err
		}
	}
	return nil
}

// makeOwnFolder makes dir 0700 where it is not there, and refuses it found as
// a link or as anything but a folder, named and never mended.
func makeOwnFolder(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("making %s: %w", dir, err)
	}
	info, err := os.Lstat(dir)
	switch {
	case err != nil:
		return err
	case info.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("%s is a link, and a login's folder is taken at its own place alone: a person puts a folder there", dir)
	case !info.IsDir():
		return fmt.Errorf("%s is not a folder: a person looks at it and puts a folder there", dir)
	}
	return nil
}

// signedInMax bounds what is read of a sign-in's time file.
const signedInMax = 128

// SignedIn is the time recorded beside the subscription account's folder of
// its last sign-in (config.Paths.SignedIn), zero where none is: a file that
// is a link or not a plain file, or holds anything but one time, is an
// error, read without following a link or waiting on what is not a file.
func SignedIn(p config.Paths, account string) (time.Time, error) {
	return readTime(p.SignedIn(account), "the sign-in time")
}

// readTime is the time in the file path beside a subscription account's
// folder, what in words, as SignedIn reads it.
func readTime(path, what string) (time.Time, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("%s %s could not be read: %w", what, path, err)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return time.Time{}, fmt.Errorf("%s %s is not a plain file", what, path)
	}
	raw, err := io.ReadAll(io.LimitReader(f, signedInMax))
	if err != nil {
		return time.Time{}, fmt.Errorf("%s %s could not be read: %w", what, path, err)
	}
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(string(raw)))
	if err != nil {
		return time.Time{}, fmt.Errorf("%s %s holds no time saasy wrote", what, path)
	}
	return at.UTC(), nil
}

// RecordSignIn writes at as the account's last sign-in, whole (writeTime).
func RecordSignIn(p config.Paths, account string, at time.Time) error {
	return writeTime(p.SignedIn(account), at)
}

// writeTime writes at into the file path, whole: a new file beside it, 0600,
// holding the time alone in RFC 3339 and UTC, moved into place.
func writeTime(path string, at time.Time) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(at.UTC().Format(time.RFC3339) + "\n")
	if err == nil {
		err = tmp.Chmod(0o600)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// SignInState is what saasy says of a subscription account's login, looked
// at and never opened: its folder; whether the folder holds its login file,
// a plain file, by its entry alone; the last sign-in recorded, zero for none,
// or why it could not be read; and the warning that the account needs a
// sign-in, or none.
type SignInState struct {
	Folder    string    `json:"folder"`
	LoginFile bool      `json:"login_file"`
	SignedIn  time.Time `json:"signed_in,omitzero"`
	Unread    string    `json:"signed_in_unread,omitempty"`
	Warning   string    `json:"warning,omitempty"`
}

// LookAtSignIn is the subscription account's SignInState at now: a folder
// with no login file needs a sign-in, and so does one whose recorded sign-in
// cannot be read, one whose login `saasy login claude` signed out with no
// sign-in recorded after it, the sign-out's time newer than the sign-in's,
// which a sign-in time the sign-out could not remove leaves, and, by
// SignInWarning, one with no sign-in recorded or one recorded SignInDue or
// more before now. Each warning names the account by its server and its
// name, anthropic.<account>, apart from an openai account of its name.
func LookAtSignIn(p config.Paths, account string, now time.Time) SignInState {
	st := SignInState{Folder: p.Login(account), LoginFile: holdsLogin(p.Login(account))}
	var err error
	if st.SignedIn, err = SignedIn(p, account); err != nil {
		st.Unread = err.Error()
	}
	out, _ := readTime(p.SignedOut(account), "the sign-out time")
	key := claudeKey(account)
	switch {
	case !st.LoginFile:
		st.Warning = fmt.Sprintf("account %s needs a sign-in: its folder %s holds no %s, Claude Code's login, as a plain file; `saasy login claude %s` signs it in", key, st.Folder, policy.LoginFiles[0], account)
	case st.Unread != "":
		st.Warning = fmt.Sprintf("account %s needs a sign-in: its recorded sign-in could not be read (%s); `saasy login claude %s` signs it in and records when", key, st.Unread, account)
	case out.After(st.SignedIn):
		st.Warning = fmt.Sprintf("account %s needs a sign-in: `saasy login claude` signed its folder's login out at %s with no sign-in recorded after it, though the folder holds a %s; `saasy login claude %s` signs it in and records when", key, out.Format(time.RFC3339), policy.LoginFiles[0], account)
	default:
		st.Warning = SignInWarning(account, st.SignedIn, now)
	}
	return st
}

// SignInWarning says that the subscription account needs a sign-in, naming
// the command, from SignInDue after its last sign-in signed, and where none
// is recorded (signed zero), as for a folder signed in by hand; "" before.
func SignInWarning(account string, signed, now time.Time) string {
	switch {
	case signed.IsZero():
		return fmt.Sprintf("account %s needs a sign-in: no sign-in recorded, as for a folder signed in by hand; `saasy login claude %s` signs it in and records when", claudeKey(account), account)
	case now.Before(signed.Add(SignInDue)):
		return ""
	}
	return fmt.Sprintf("account %s needs a sign-in: it was last signed in %s, and its login ends about four weeks after a sign-in, which its renewals do not move; `saasy login claude %s` signs it in again", claudeKey(account), signed.Format(time.RFC3339), account)
}

// claudeKey is the subscription account named account as a warning names
// it, by its server and its name.
func claudeKey(account string) string {
	return config.AccountKey{Server: config.ServerAnthropic, Name: account}.String()
}
