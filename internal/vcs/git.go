package vcs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// profile says which config a daemon git call may read beyond the repo's
// own and the flags we pin.
type profile int

const (
	// local reads no system and no global config. Everything that handles
	// builder-authored content runs here, so the Chief's filters, attributes,
	// and aliases never process a builder's files.
	local profile = iota
	// network keeps the global config, because that is where the credential
	// helper and SSH settings for the code host live. Only calls that talk
	// to a remote written as a URL use it (remoteProfile).
	network
)

// remoteProfile is the profile of a call that reaches the remote: local for
// a folder on this machine, written as an absolute path, which needs no
// credential helper and no SSH command, so the global config has nothing to
// give it; network for a URL. The form is judged by the text alone, as
// CheckRemote judges it, and nothing is asked of the disk.
func remoteProfile(remote string) profile {
	if filepath.IsAbs(remote) {
		return local
	}
	return network
}

// localArgs are pinned on top of hardenedArgs for local calls. The global
// attributes file is read from its default location even when the global
// config is not, so it is pointed at nothing.
var localArgs = []string{"-c", "core.attributesFile=" + os.DevNull}

// waitDelay bounds how long a finished or killed git call waits for its
// output pipes. Git starts helpers (upload-pack, ssh, a credential helper)
// that can outlive it holding those pipes, and without a bound a cancelled
// call would hang on them.
const waitDelay = 10 * time.Second

// minGit is the oldest git saasy runs with. 2.45.1 is the security release
// for CVE-2024-32465, code execution when cloning an untrusted repository,
// and 2.45.0 is where lazy fetching can first be turned off, which gitEnv
// does. The vector both close: a builder's clone that names a promisor
// remote whose URL is a command, and a missing object to make the clone's
// upload-pack go and fetch from it. The planted-promisor tests check the
// behaviour itself on whatever git is installed.
var minGit = [3]int{2, 45, 1}

var gitVersionRe = regexp.MustCompile(`^git version (\d+)\.(\d+)(?:\.(\d+))?`)

// checkGitVersion reads the output of `git version` and refuses anything
// older than minGit. A distribution's older git with the fix backported is
// refused too: the number is all that can be checked.
func checkGitVersion(out string) error {
	m := gitVersionRe.FindStringSubmatch(strings.TrimSpace(out))
	if m == nil {
		return fmt.Errorf("cannot read a version from `git version` output %q", strings.TrimSpace(out))
	}
	var got [3]int
	for i := range got {
		if m[i+1] != "" {
			got[i], _ = strconv.Atoi(m[i+1])
		}
	}
	for i := range got {
		if got[i] != minGit[i] {
			if got[i] > minGit[i] {
				return nil
			}
			return fmt.Errorf("git %d.%d.%d is older than %d.%d.%d, the oldest saasy runs with: earlier versions can be made to run a command by a repository they fetch from (CVE-2024-32465). Install a current git; a distribution's patched older version is refused as well, because the version number is all saasy can check",
				got[0], got[1], got[2], minGit[0], minGit[1], minGit[2])
		}
	}
	return nil
}

var gitChecked struct {
	once sync.Once
	err  error
}

// requireGit checks the installed git once per process, before the first
// daemon git call. It does not take the caller's context: the answer is
// kept for the life of the process, and one cancelled call must not become
// every later call's error.
func requireGit() error {
	gitChecked.once.Do(func() {
		cmd := exec.Command("git", "version")
		cmd.Env = gitEnv(local)
		cmd.WaitDelay = waitDelay
		out, err := cmd.Output()
		if err != nil {
			gitChecked.err = fmt.Errorf("running git: %w (git %d.%d.%d or newer must be on the PATH)", err, minGit[0], minGit[1], minGit[2])
			return
		}
		gitChecked.err = checkGitVersion(string(out))
	})
	return gitChecked.err
}

// gitEnv builds the environment for one daemon git call. Every inherited
// GIT_* variable is dropped: GIT_DIR, GIT_INDEX_FILE, GIT_CONFIG_* and the
// rest redirect git wholesale, and a daemon call must behave the same
// wherever saasy was started from. Settings the remote needs (an SSH
// command, a credential helper) belong in the global git config.
//
// GIT_NO_LAZY_FETCH stops git, and the upload-pack it starts in a
// builder's clone, from fetching a missing object from a promisor remote
// named in that repository's config, which can be a command to run.
//
// GIT_NO_REPLACE_OBJECTS makes git read the object an ID names and never
// one a ref under refs/replace says to read in its place: whoever can write
// a repository's git folder could otherwise have a commit read with a file
// it does not hold. GIT_GRAFT_FILE points git at no grafts file, for the same
// reason: a file under the git folder's info/ can otherwise give a commit
// other parents than it has, and git's count of who is ahead of whom follows
// it.
//
// GIT_OPTIONAL_LOCKS=0 keeps a command that only reads, such as status, from
// rewriting the index on the side.
func gitEnv(p profile, extra ...string) []string {
	inherited := os.Environ()
	env := make([]string, 0, len(inherited)+len(extra)+7)
	for _, kv := range inherited {
		if strings.HasPrefix(kv, "GIT_") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE="+os.DevNull, "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	if p == local {
		env = append(env, "GIT_CONFIG_GLOBAL="+os.DevNull)
	}
	return append(env, extra...)
}

// gitError is a failed daemon git call. Exit is git's exit status, which
// several callers branch on (merge-base --is-ancestor, symbolic-ref -q).
type gitError struct {
	Args   []string
	Exit   int
	Stderr string
	Err    error
}

func (e *gitError) Error() string {
	args, stderr := strings.Join(e.Args, " "), e.Stderr
	if len(e.Args) != 0 && (e.Args[0] == "fetch" || e.Args[0] == "ls-remote") {
		args, stderr = WithoutURLLogin(args), WithoutURLLogin(stderr)
	}
	msg := firstLine(stderr)
	if msg == "" {
		msg = e.Err.Error()
	}
	return fmt.Sprintf("git %s: %s", args, msg)
}

// A remote may occur several times, in the arguments and again in what
// git prints. Remove the whole login before shortening any diagnostic.
// Stop at the authority, since an @ in the path belongs to the path. A login
// may have had a secret taken out of it, and holds the words in its place then.
var urlLogin = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://(?:\[[^\[\]]* removed\]|[^/\s?#])*@`)

func WithoutURLLogin(text string) string {
	if !strings.Contains(text, "://") || !strings.Contains(text, "@") {
		return text
	}
	return urlLogin.ReplaceAllStringFunc(text, func(match string) string {
		scheme, login, _ := strings.Cut(match, "://")
		if login == "git@" && strings.EqualFold(scheme, "ssh") {
			return match
		}
		return scheme + "://"
	})
}

func (e *gitError) Unwrap() error { return e.Err }

// exitCode returns git's exit status when err is a gitError, else -1.
func exitCode(err error) int {
	var ge *gitError
	if errors.As(err, &ge) {
		return ge.Exit
	}
	return -1
}

// firstLine keeps one line of what git said: the first that is not a hint
// or a warning, which carries the reason (a program git started, such as
// ssh, says its own before git's "fatal:"), or else the first. The rest is
// boilerplate that only clutters a message.
func firstLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for _, line := range lines {
		if !strings.HasPrefix(line, "hint:") && !strings.HasPrefix(line, "warning:") {
			return line
		}
	}
	return lines[0]
}

// call is one hardened git invocation. Every git process this package
// starts goes through it: hooks off, fsmonitor off, no system config, no
// inherited GIT_* variables, and the global config only for the network
// profile.
type call struct {
	profile profile
	// dir is where git runs (-C dir): a repository saasy owns, or the
	// parent of one about to be created. The only repo config in play is
	// that directory's, never that of wherever saasy was started.
	dir string
	// config are extra -c key=value pairs for this call.
	config []string
	// env are extra variables for this call, added after the GIT_* scrub.
	env []string
	// minted is when the host made the credential env carries to it, for one
	// the host may refuse for a short while after (Reach.Minted); zero for
	// any other, and for a call that carries none.
	minted time.Time
	// stdin is what the call reads on standard input; nothing when nil.
	stdin []byte
	// group starts the call in a process group of its own, as the gate starts
	// a check (BuilderRepo.OwnGroup): a signal to the caller's group does not
	// reach it, and its context's end stops its whole group.
	group bool
}

// command builds the hardened git process for args.
func (c call) command(ctx context.Context, args []string) *exec.Cmd {
	full := append([]string{}, hardenedArgs...)
	if c.profile == local {
		full = append(full, localArgs...)
	}
	for _, kv := range c.config {
		full = append(full, "-c", kv)
	}
	full = append(full, "-C", c.dir)
	full = append(full, args...)

	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = gitEnv(c.profile, c.env...)
	if c.stdin != nil {
		cmd.Stdin = bytes.NewReader(c.stdin)
	}
	// A cancelled call is asked to stop before it is killed: git removes its
	// own lock files when it is asked, and a killed git leaves index.lock
	// behind, after which every later call in that repository fails. What
	// has not stopped within waitDelay is killed.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	if c.group {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	}
	cmd.WaitDelay = waitDelay
	if observe != nil {
		observe(cmd)
	}
	if Observe != nil {
		Observe(cmd)
	}
	return cmd
}

// observe, when a test sets it, is handed every git process this package
// starts, before it starts: its command line is what ps would show. Observe is
// the same for a test of another package, a run's, and changes nothing of the
// process; both are empty unless a test sets them.
var (
	observe func(*exec.Cmd)
	Observe func(*exec.Cmd)
)

// pipe runs git and hands read what it prints, as it prints it: for output
// that has no bound, a file of any size, which run would hold whole. What
// read leaves unread is dropped. read's error is returned before git's own.
func (c call) pipe(ctx context.Context, read func(io.Reader) error, args ...string) error {
	if err := requireGit(); err != nil {
		return err
	}
	cmd := c.command(ctx, args)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return &gitError{Args: args, Exit: -1, Err: err}
	}
	readErr := read(out)
	_, _ = io.Copy(io.Discard, out)
	if err := cmd.Wait(); err != nil && readErr == nil {
		ge := &gitError{Args: args, Exit: -1, Stderr: stderr.String(), Err: err}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			ge.Exit = ee.ExitCode()
		}
		return ge
	}
	return readErr
}

// Version is what the installed git calls itself, such as "git version
// 2.47.1", for a run's record.
func Version(ctx context.Context) (string, error) {
	out, err := call{profile: local, dir: os.TempDir()}.run(ctx, "version")
	return strings.TrimSpace(out), err
}

func (c call) run(ctx context.Context, args ...string) (string, error) {
	if err := requireGit(); err != nil {
		return "", err
	}
	cmd := c.command(ctx, args)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		ge := &gitError{Args: args, Exit: -1, Stderr: stderr.String(), Err: err}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			ge.Exit = ee.ExitCode()
		}
		return stdout.String(), ge
	}
	return stdout.String(), nil
}
