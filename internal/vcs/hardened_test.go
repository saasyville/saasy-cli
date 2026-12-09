package vcs

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// hardenedWords are the flags every git the package starts through call
// carries first, as written here and not read from the package.
var hardenedWords = []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "advice.graftFileDeprecated=false"}

// isHardened reports whether a git command line carries hardenedWords first,
// then -C and its folder, and then its subcommand: other -c pairs alone
// between the first two, git's own options alone between the last two.
func isHardened(args []string) bool {
	if len(args) < 1+len(hardenedWords) || !slices.Equal(args[1:1+len(hardenedWords)], hardenedWords) {
		return false
	}
	at := slices.Index(args, "-C")
	for i := 1 + len(hardenedWords); i < at; i += 2 {
		if args[i] != "-c" {
			return false
		}
	}
	_, command := pairsBefore(args)
	return at > len(hardenedWords) && command != "" && slices.Index(args[at+2:], command) >= 0
}

// Every git process a collect, a branch, a fetch, a push, and a clone, with
// local links and without, start carries the hardened flags before -C and its
// subcommand, every command line seen before it starts. Through fakeGit, with
// no git run. A held repository's commit, which needs git, is
// TestEveryGitAHeldRepositorysCommitStartsIsHardened.
func TestEveryGitACollectABranchAFetchAPushAndACloneStartIsHardened(t *testing.T) {
	onBranch := "ref: refs/heads/" + fakeBranch + "\tHEAD\n" + fakeTip + "\tHEAD\n" + fakeTip + "\trefs/heads/" + fakeBranch + "\n"
	answer := func(args []string) fake {
		last := args[len(args)-1]
		switch {
		case slices.Contains(args, "ls-remote"):
			return fake{out: onBranch}
		case strings.HasSuffix(last, "^{tree}"):
			return fake{out: last[:8] + "\n"}
		case slices.Contains(args, "rev-parse"):
			return fake{out: fakeTip + "\n"}
		case slices.Contains(args, "--reverse"):
			return fake{out: fakeTip + "\nex-3f9a1c2\n"}
		}
		return fake{}
	}
	for _, c := range []struct {
		name, command string
		call          func(r BuilderRepo) error
	}{
		{"a collect", "fetch", func(r BuilderRepo) error {
			gitFolder(t, r.Clone)
			_, err := r.Collect(t.Context(), Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase})
			return err
		}},
		{"a branch", "update-ref", func(r BuilderRepo) error { _, err := r.Branch(t.Context(), "ex-3f9a1c2", "a title"); return err }},
		{"a fetch", "fetch", func(r BuilderRepo) error {
			_, err := r.FetchRound(t.Context(), "ex-3f9a1c2", fakeBranch, fakeBase, fakeTip)
			return err
		}},
		{"a push", "push", func(r BuilderRepo) error {
			r.Origin = func(context.Context) (Reach, error) {
				return Reach{URL: "https://github.com/org/api.git", Header: "Authorization: Basic eC1hY2Nlc3MtdG9rZW46dG9r"}, nil
			}
			return r.Push(t.Context(), Collected{Branch: Branch{Name: fakeBranch, Ticket: "ex-3f9a1c2", Base: fakeBase}, Tip: fakeTip})
		}},
		{"a clone", "clone", func(BuilderRepo) error {
			return Clone(t.Context(), "/srv/git/api.git", filepath.Join(t.TempDir(), "clone"))
		}},
		{"a clone with no local links", "clone", func(BuilderRepo) error {
			return CloneNoLocal(t.Context(), "/srv/git/records", filepath.Join(t.TempDir(), "clone"))
		}},
	} {
		seen := fakeGit(t, answer)
		if err := c.call(fakeRepo(t)); err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		commands := 0
		for _, call := range *seen {
			if _, command := pairsBefore(call.args); command == c.command {
				commands++
			}
			if !isHardened(call.args) {
				t.Errorf("%s: %q does not carry %q before -C and its subcommand", c.name, call.args, hardenedWords)
			}
		}
		if commands == 0 {
			t.Errorf("%s started no %s: %d calls seen", c.name, c.command, len(*seen))
		}
	}
}

// gitCall is one call the stand-in git of gitOnThePath was started for: its
// arguments, and its environment as it ran.
type gitCall struct {
	args string
	env  map[string]string
}

// gitOnThePath puts a stand-in git first on the PATH, which writes each
// call's arguments and environment down and answers `git version` as a git
// saasy takes, and has the version asked again; it returns the reading of
// what was written down. Not parallel: it sets the environment and the
// package's answer to the version check, which its cleanup puts back to
// unasked.
func gitOnThePath(t *testing.T) func() []gitCall {
	t.Helper()
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "calls")
	script := "#!/bin/sh\nprintf 'call %s\\n' \"$*\" >> '" + log + "'\nenv >> '" + log + "'\necho end >> '" + log + "'\n" +
		"if [ \"$1\" = version ]; then echo 'git version 2.50.1'; fi\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	gitChecked.once, gitChecked.err = sync.Once{}, nil
	t.Cleanup(func() { gitChecked.once, gitChecked.err = sync.Once{}, nil })
	return func() []gitCall {
		t.Helper()
		raw, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		var calls []gitCall
		for _, block := range strings.SplitAfter(string(raw), "\nend\n") {
			args, env, ok := strings.Cut(strings.TrimSuffix(block, "end\n"), "\n")
			if !ok {
				continue
			}
			c := gitCall{args: strings.TrimPrefix(args, "call "), env: map[string]string{}}
			for _, kv := range strings.Split(env, "\n") {
				if k, v, ok := strings.Cut(kv, "="); ok {
					c.env[k] = v
				}
			}
			calls = append(calls, c)
		}
		return calls
	}
}

// The installed git's version is asked once in a process, before its first
// git call: a second call, and a third by the other way a call runs, start no
// `git version`.
func TestGitsVersionIsAskedOnceBeforeTheFirstCall(t *testing.T) {
	calls := gitOnThePath(t)
	dir := t.TempDir()
	for range 2 {
		if _, err := (call{profile: local, dir: dir}).run(t.Context(), "status"); err != nil {
			t.Fatal(err)
		}
	}
	if err := (call{profile: local, dir: dir}).pipe(t.Context(), func(io.Reader) error { return nil }, "status"); err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, c := range calls() {
		said = append(said, c.args)
	}
	if len(said) != 4 || said[0] != "version" || slices.Contains(said[1:], "version") {
		t.Errorf("the git started: %q; want the version once, first, then the three calls", said)
	}
}

// Every git process the package starts, the version check's among them, has
// GIT_NO_REPLACE_OBJECTS=1, GIT_GRAFT_FILE=/dev/null, GIT_OPTIONAL_LOCKS=0,
// and LC_ALL=C in its environment under each profile, as the process sees
// it: an inherited GIT_ value of any of them dropped, and an inherited
// LC_ALL overridden.
func TestEveryGitHasTheVariablesThatPinWhatItReads(t *testing.T) {
	t.Setenv("GIT_NO_REPLACE_OBJECTS", "0")
	t.Setenv("GIT_GRAFT_FILE", "/elsewhere/grafts")
	t.Setenv("GIT_OPTIONAL_LOCKS", "1")
	t.Setenv("LC_ALL", "fr_FR.UTF-8")
	calls := gitOnThePath(t)
	dir := t.TempDir()
	if _, err := (call{profile: local, dir: dir}).run(t.Context(), "status"); err != nil {
		t.Fatal(err)
	}
	if _, err := (call{profile: network, dir: dir}).run(t.Context(), "ls-remote", "https://github.com/org/api.git"); err != nil {
		t.Fatal(err)
	}
	seen := calls()
	if len(seen) != 3 {
		t.Fatalf("the git started: %d; want the version check and a call of each profile", len(seen))
	}
	for i, c := range seen {
		for name, want := range map[string]string{"GIT_NO_REPLACE_OBJECTS": "1", "GIT_GRAFT_FILE": "/dev/null", "GIT_OPTIONAL_LOCKS": "0", "LC_ALL": "C"} {
			if got, ok := c.env[name]; !ok || got != want {
				t.Errorf("call %d, %q: %s=%q, want %q", i, c.args, name, got, want)
			}
		}
	}
}

// A cancelled git call is asked to stop with SIGTERM, which git removes its
// lock files on: the call alone, or its whole group where it runs in a group
// of its own, a child in the group asked too; and git is killed when it has
// not ended 10 seconds after: the 10 seconds read on each command, and the
// kill seen after a wait the row shortens, so that it waits no 10 seconds.
// Each command is the one the package builds, with the program swapped for a
// shell that says what reached it.
func TestACancelledGitCallIsAskedToStopAndKilledTenSecondsAfter(t *testing.T) {
	t.Parallel()
	// start starts the call, its wait after its stop is asked shortened to
	// wait where that is not zero.
	start := func(t *testing.T, group bool, script string, wait time.Duration) (*exec.Cmd, context.CancelFunc, string) {
		t.Helper()
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(t.Context())
		cmd := (call{profile: local, dir: dir, group: group}).command(ctx, []string{"status"})
		if cmd.WaitDelay != 10*time.Second {
			t.Errorf("group %v: the call waits %s after its stop is asked, want 10s", group, cmd.WaitDelay)
		}
		cmd.Path, cmd.Args, cmd.Env = "/bin/sh", []string{"sh", "-c", script, "sh", dir}, nil
		if wait != 0 {
			cmd.WaitDelay = wait
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
				return cmd, cancel, dir
			}
		}
		t.Fatal("the stand-in did not start")
		return nil, nil, ""
	}
	// The child goes on until the call's folder is gone, where it is not
	// asked to stop.
	const asked = `trap 'echo git >> "$1/said"; exit 0' TERM
(trap 'echo child >> "$1/said"; exit 0' TERM; while [ -d "$1" ]; do sleep 0.05; done) &
touch "$1/ready"
while :; do sleep 0.05; done`
	for group, want := range map[bool][]string{false: {"git"}, true: {"child", "git"}} {
		cmd, cancel, dir := start(t, group, asked, 0)
		cancel()
		_ = cmd.Wait()
		// The child's word may come a moment after git's end: what is wanted
		// is waited for, and then a little more for a word that is not.
		said := func() []string {
			raw, _ := os.ReadFile(filepath.Join(dir, "said"))
			return slices.Sorted(slices.Values(strings.Fields(string(raw))))
		}
		for until := time.Now().Add(2 * time.Second); len(said()) < len(want) && time.Now().Before(until); {
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(200 * time.Millisecond)
		if got := said(); !slices.Equal(got, want) {
			t.Errorf("group %v: asked to stop %q, want %q", group, got, want)
		}
	}
	const wait = 300 * time.Millisecond
	cmd, cancel, _ := start(t, false, `trap '' TERM; touch "$1/ready"; while :; do sleep 0.05; done`, wait)
	began := time.Now()
	cancel()
	_ = cmd.Wait()
	took := time.Since(began)
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL || took < wait || took > 5*time.Second {
		t.Errorf("a git that does not stop: ended %v after %s; want killed once its wait of %s is over", cmd.ProcessState, took, wait)
	}
}

// A failed git call's error reads git, its arguments, and the first line git
// wrote that is no hint or warning, or the start's own error where git wrote
// nothing; a caller reads git's own exit status from it. Through fakeGit,
// each way a call runs.
func TestAFailedGitCallSaysItsArgumentsAndReasonAndKeepsItsStatus(t *testing.T) {
	for _, c := range []struct {
		name, sh, want string
		status         int
	}{
		{"a reason after a hint and a warning", "printf 'hint: one\\nwarning: two\\nfatal: the reason\\nmore\\n' >&2; exit 3", "git merge-base --is-ancestor a b: fatal: the reason", 3},
		{"nothing said", "exit 128", "git merge-base --is-ancestor a b: exit status 128", 128},
	} {
		fakeGit(t, func([]string) fake { return fake{sh: c.sh} })
		_, ran := (call{profile: local, dir: t.TempDir()}).run(t.Context(), "merge-base", "--is-ancestor", "a", "b")
		piped := (call{profile: local, dir: t.TempDir()}).pipe(t.Context(), func(r io.Reader) error { _, err := io.Copy(io.Discard, r); return err }, "merge-base", "--is-ancestor", "a", "b")
		for way, err := range map[string]error{"run": ran, "pipe": piped} {
			var ge *gitError
			if err == nil || err.Error() != c.want || exitCode(err) != c.status || !errors.As(err, &ge) || ge.Exit != c.status {
				t.Errorf("%s, by %s: %v, status %d; want %q and %d", c.name, way, err, exitCode(err), c.want, c.status)
			}
		}
	}
}
