package credentials

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// standInClaude is a ClaudeBoundary whose runtime is a stand-in that copies
// the settings it is started with, their path, and its environment into
// record, then starts what it was given, and whose CLI is a stand-in that
// writes its arguments and working folder there, runs then, and with signIn
// leaves a login file of mode 0 in its CLAUDE_CONFIG_DIR, as Claude Code's
// sign-in leaves it; its scratch folder is made in a temporary folder of the
// test's.
func standInClaude(t *testing.T, record, then string) ClaudeBoundary {
	t.Helper()
	runtime := filepath.Join(t.TempDir(), "runtime")
	script := "cp \"$2\" '" + filepath.Join(record, "settings.json") + "'\necho \"$2\" > '" + filepath.Join(record, "settings-path") + "'\n/usr/bin/env > '" + filepath.Join(record, "env") + "'\nshift 3\nexec \"$@\"\n"
	if err := os.WriteFile(runtime, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(t.TempDir(), "2.1.292", "claude")
	if err := os.MkdirAll(filepath.Dir(cli), 0o700); err != nil {
		t.Fatal(err)
	}
	stand := "#!/bin/sh\necho \"$@\" > '" + filepath.Join(record, "args") + "'\npwd -P > '" + filepath.Join(record, "pwd") + "'\n" + then +
		"if [ \"$2\" = login ]; then : > \"$CLAUDE_CONFIG_DIR/.credentials.json\"; chmod 0 \"$CLAUDE_CONFIG_DIR/.credentials.json\"; fi\n"
	if err := os.WriteFile(cli, []byte(stand), 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return ClaudeBoundary{Claude: cli, Runtime: policy.Runtime{Node: "/bin/sh", File: runtime}, Home: "/Users/mayor", Root: "/Users/mayor/.saasy", Credentials: "/Users/mayor/.saasy/credentials", User: "mayor", tmpRoot: root}
}

// runtimeSettings are the settings a stand-in runtime was started with.
type runtimeSettings struct {
	Network struct {
		AllowedDomains    []string
		AllowLocalBinding bool
	}
	Filesystem struct{ DenyRead, AllowRead, AllowWrite, DenyWrite []string }
	AllowPty   bool
}

func readSettings(t *testing.T, record string) (runtimeSettings, string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(record, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s runtimeSettings
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s, string(raw)
}

// The sign-in's boundary: the pinned CLI's `auth login` inside the runtime,
// started in an empty folder of its own, opening the account's folder whole
// to read and write, the CLI's folder to read, its temporary folder to read
// and write and its start folder to read, reaching Anthropic's three hosts
// alone, with a terminal and local listening, and denying reads under the
// home folder, the user data roots, saasy's root, and the credentials folder;
// its environment exactly the sign-in's names, nothing of saasy's own. Its
// scratch folder holds the settings and three siblings, the runtime's own
// temp folder, closed to reads and held by no opening, the CLI's, and the
// start folder. The sign-out's opens the folder by its login's names alone,
// the state file to read, with no terminal and no listening.
func TestASignInsBoundaryOpensTheAccountsFolderWhole(t *testing.T) {
	t.Setenv("GH_TOKEN", "a-token-of-the-users-own")
	record := t.TempDir()
	b := standInClaude(t, record, "")
	folder, err := policy.TrueLocation(filepath.Join(t.TempDir(), "logins", "plan"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd, done, err := b.command(t.Context(), folder, true, []string{"auth", "login"})
	if err != nil {
		t.Fatal(err)
	}
	done()
	var names []string
	for _, kv := range cmd.Env {
		name, _, _ := strings.Cut(kv, "=")
		names = append(names, name)
	}
	if want := []string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "CLAUDE_CODE_SHELL", "CLAUDE_CODE_TMPDIR", "CLAUDE_CONFIG_DIR", "DISABLE_AUTOUPDATER", "HOME", "LANG", "PATH", "TERM", "TMPDIR", "USER"}; !slices.Equal(names, want) {
		t.Errorf("the environment's names: %q, want %q", names, want)
	}
	if !cmd.SysProcAttr.Setpgid || cmd.Cancel == nil {
		t.Errorf("the sign-in is not a process group of its own: %+v", cmd.SysProcAttr)
	}

	if err := b.SignIn(t.Context(), folder); err != nil {
		t.Fatal(err)
	}
	s, raw := readSettings(t, record)
	fs := s.Filesystem
	if len(fs.AllowRead) != 4 || fs.AllowRead[0] != folder || fs.AllowRead[1] != filepath.Dir(b.Claude) || filepath.Base(fs.AllowRead[2]) != "tmp" || filepath.Base(fs.AllowRead[3]) != "start" ||
		!slices.Equal(fs.AllowWrite, []string{folder, fs.AllowRead[2]}) || !slices.Contains(fs.DenyWrite, "/tmp/claude") {
		t.Errorf("what the sign-in opens: %s", raw)
	}
	for _, denied := range []string{b.Home, b.Root, b.Credentials, "/Users", "/private/var/folders", "/Volumes"} {
		if !slices.Contains(fs.DenyRead, denied) {
			t.Errorf("the sign-in's boundary does not deny reads under %s: %s", denied, raw)
		}
	}
	if !slices.Equal(s.Network.AllowedDomains, []string{"api.anthropic.com", "claude.ai", "platform.claude.com"}) || !s.Network.AllowLocalBinding || !s.AllowPty {
		t.Errorf("the sign-in's network and terminal: %s", raw)
	}
	env, _ := os.ReadFile(filepath.Join(record, "env"))
	args, _ := os.ReadFile(filepath.Join(record, "args"))
	pwd, _ := os.ReadFile(filepath.Join(record, "pwd"))
	for _, want := range []string{"\nCLAUDE_CONFIG_DIR=" + folder + "\n", "\nCLAUDE_CODE_TMPDIR=" + fs.AllowRead[2] + "\n", "\nDISABLE_AUTOUPDATER=1\n", "\nCLAUDE_CODE_SHELL=bash\n", "\nUSER=mayor\n", "\nHOME=/Users/mayor\n"} {
		if !strings.Contains("\n"+string(env), want) {
			t.Errorf("the sign-in's environment lacks %q:\n%s", want, env)
		}
	}
	if strings.Contains(string(env), "a-token-of-the-users-own") || strings.TrimSpace(string(args)) != "auth login" || strings.TrimSpace(string(pwd)) != fs.AllowRead[3] {
		t.Errorf("the sign-in ran as %q in %q, with:\n%s", args, pwd, env)
	}
	_, own, _ := strings.Cut(string(env), "\nTMPDIR=")
	own, _, _ = strings.Cut(own, "\n")
	settingsAt, _ := os.ReadFile(filepath.Join(record, "settings-path"))
	scratch := filepath.Dir(own)
	if filepath.Base(own) != "rt" || filepath.Dir(fs.AllowRead[2]) != scratch || filepath.Dir(fs.AllowRead[3]) != scratch || filepath.Dir(strings.TrimSpace(string(settingsAt))) != scratch || filepath.Dir(scratch) != b.tmpRoot {
		t.Errorf("the runtime's folder %s, the CLI's %s, the start %s, and the settings %s are not side by side in one scratch folder under %s", own, fs.AllowRead[2], fs.AllowRead[3], settingsAt, b.tmpRoot)
	}
	for _, open := range append(slices.Clone(fs.AllowRead), fs.AllowWrite...) {
		if open == scratch || strings.HasPrefix(own+"/", open+"/") || strings.HasPrefix(open+"/", own+"/") {
			t.Errorf("the sign-in opens %s, which is, holds, or lies in the runtime's own folder %s", open, own)
		}
	}
	if !slices.ContainsFunc(fs.DenyRead, func(d string) bool { return strings.HasPrefix(own, d+"/") }) {
		t.Errorf("the runtime's own folder %s lies under no folder closed to reads: %s", own, raw)
	}
	if _, err := os.Lstat(filepath.Dir(fs.AllowRead[2])); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the sign-in's temporary folder is left: %v", err)
	}

	if err := b.SignOut(t.Context(), folder); err != nil {
		t.Fatal(err)
	}
	s, raw = readSettings(t, record)
	read, write := s.Filesystem.AllowRead, s.Filesystem.AllowWrite
	for _, name := range policy.LoginFiles {
		for _, path := range []string{filepath.Join(folder, name), filepath.Join(folder, name) + "*"} {
			if !slices.Contains(read, path) || !slices.Contains(write, path) {
				t.Errorf("the sign-out does not open %s: %s", path, raw)
			}
		}
	}
	if !slices.Contains(read, filepath.Join(folder, ".claude.json")) || slices.Contains(write, filepath.Join(folder, ".claude.json")) || slices.Contains(read, folder) || slices.Contains(write, folder) || s.AllowPty || s.Network.AllowLocalBinding {
		t.Errorf("the sign-out's boundary: %s", raw)
	}
	if args, _ := os.ReadFile(filepath.Join(record, "args")); strings.TrimSpace(string(args)) != "auth logout" {
		t.Errorf("the sign-out ran as %q", args)
	}
}

// The sign-in is started in the terminal's foreground where saasy's standard
// input is its terminal and saasy holds the foreground, a group of its own
// still, stopped as one; in a group of its own in the background otherwise,
// a pipe and a device that is no terminal being none. The sign-out is started
// in a session of its own, with no terminal and no standard input, whatever
// saasy holds, so that the terminal's job control cannot stop it and a Ctrl-C
// reaches saasy alone. The pseudo-terminal's rows are
// TestTheSignInRunsInTheTerminalsForeground and
// TestTheSignOutRunsWithNoTerminal.
func TestASignInOnAPersonsTerminalIsStartedInItsForeground(t *testing.T) {
	b := standInClaude(t, t.TempDir(), "")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if foreground(r) != -1 || foreground(null) != -1 || foreground(nil) != -1 {
		t.Error("a pipe, a device that is no terminal, or none is taken for a terminal saasy holds")
	}
	was := foreground
	t.Cleanup(func() { foreground = was })
	for _, signIn := range []bool{true, false} {
		b.Stdin = r
		foreground = func(in io.Reader) int {
			if in != r {
				return -1
			}
			return 7
		}
		cmd, done, err := b.command(t.Context(), t.TempDir(), signIn, []string{"auth"})
		if err != nil {
			t.Fatal(err)
		}
		done()
		if a := cmd.SysProcAttr; signIn && (!a.Foreground || a.Ctty != 7 || cmd.Stdin != r) || !signIn && (a.Foreground || a.Setpgid || a.Setctty || !a.Setsid || cmd.Stdin != nil) || cmd.Cancel == nil {
			t.Errorf("on saasy's terminal (sign-in %v): %+v, its input %v", signIn, a, cmd.Stdin)
		}
		foreground = func(io.Reader) int { return -1 }
		if cmd, done, err = b.command(t.Context(), t.TempDir(), signIn, []string{"auth"}); err != nil {
			t.Fatal(err)
		}
		done()
		if a := cmd.SysProcAttr; a.Foreground || a.Setpgid != signIn || a.Setsid == signIn {
			t.Errorf("with no terminal saasy holds (sign-in %v): %+v", signIn, a)
		}
	}
}

// The runtime binds its proxy's socket in its own temp folder, and macOS
// gives a socket's path 104 bytes: the scratch folder is made under /tmp at
// its true location, so that the runtime's folder joined to the longest
// socket name the runtime makes, srt-mux-<pid>-<count>.sock, leaves room.
// What is measured is the runtime's folder as the code makes it, with the
// scratch folder's random part at the longest os.MkdirTemp writes. Where
// /tmp can be looked at and written, the code makes it there, and the row
// proves the root it finds as well. Where the session closes the machine's
// temp root, the code makes it under a folder of the test's instead, and the
// row puts what the code made under /private/tmp, macOS's /tmp: it proves
// the length of the folders the code makes, and not the root the code finds.
func TestTheSignInsRuntimeFolderLeavesRoomForItsSocket(t *testing.T) {
	root, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		// A session cannot look at /tmp, macOS's link to /private/tmp.
		root = "/private/tmp"
	}
	b := standInClaude(t, t.TempDir(), "")
	b.tmpRoot = ""
	// The runtime's folder the command was given, under the root it was made
	// in.
	ownOf := func(cmd *exec.Cmd, under string) string {
		t.Helper()
		for _, kv := range cmd.Env {
			if v, ok := strings.CutPrefix(kv, "TMPDIR="); ok {
				rel, err := filepath.Rel(under, v)
				if err != nil || strings.HasPrefix(rel, "..") || strings.Count(rel, "/") != 1 {
					t.Fatalf("the runtime's own folder %s is not a folder of a scratch folder under %s", v, under)
				}
				return rel
			}
		}
		t.Fatal("the command is given no runtime folder")
		return ""
	}
	var made string
	cmd, done, err := b.command(t.Context(), t.TempDir(), true, []string{"auth", "login"})
	switch {
	case err == nil:
		defer done()
		made = ownOf(cmd, root)
	case strings.Contains(err.Error(), root+"/"+scratchPrefix), strings.Contains(err.Error(), "locating the machine's temp root: lstat /tmp:"):
		t.Logf("the machine's temp root is closed here (%v); the folders the code makes are measured under %s", err, root)
		if b.tmpRoot, err = filepath.EvalSymlinks(t.TempDir()); err != nil {
			t.Fatal(err)
		}
		cmd, done, err := b.command(t.Context(), t.TempDir(), true, []string{"auth", "login"})
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		made = ownOf(cmd, b.tmpRoot)
	default:
		t.Fatalf("the scratch folder is not made under %s: %v", root, err)
	}
	scratch, own := filepath.Split(made)
	longest := filepath.Join(root, strings.TrimRight(filepath.Clean(scratch), "0123456789")+"4294967295", own)
	if !strings.HasPrefix(filepath.Base(filepath.Dir(longest)), scratchPrefix) || own != scratchRuntime {
		t.Errorf("the runtime's own folder is %s, not %s/ of a scratch folder %s<number>", made, scratchRuntime, scratchPrefix)
	}
	if socket := filepath.Join(longest, "srt-mux-4194304-4294967295.sock"); len(socket) > 104-32 {
		t.Errorf("the runtime's socket %s is %d bytes, too near macOS's 104", socket, len(socket))
	}
}

// The sign-in's processes: one of its group that outlives the runtime, the
// group's leader, is ended before run returns, so that nothing writes in the
// account's folder once the account's lock is let go.
func TestNoProcessOfASignInsGroupOutlivesIt(t *testing.T) {
	record := t.TempDir()
	b := standInClaude(t, record, "echo $$ > '"+filepath.Join(record, "group")+"'\n(sleep 30; touch '"+filepath.Join(record, "late")+"') &\n")
	if err := b.run(t.Context(), t.TempDir(), true, "auth", "login"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(record, "group"))
	pgid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	if pgid <= 1 {
		t.Fatalf("the sign-in wrote no group: %q", raw)
	}
	t.Cleanup(func() { syscall.Kill(-pgid, syscall.SIGKILL) })
	if err := syscall.Kill(-pgid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("a process of the sign-in's group %d is left once run returned: %v", pgid, err)
	}
}

// A scratch folder that cannot be removed after the CLI is said, naming the
// folder, and not passed over in silence.
func TestASignInsScratchFolderNotRemovedIsSaid(t *testing.T) {
	b := standInClaude(t, t.TempDir(), "")
	_, done, err := b.command(t.Context(), t.TempDir(), true, []string{"auth", "login"})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(b.tmpRoot)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the scratch folder: %v, %v", entries, err)
	}
	made := filepath.Join(b.tmpRoot, entries[0].Name())
	if err := os.Chmod(b.tmpRoot, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(b.tmpRoot, 0o700) })
	var logged strings.Builder
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	defer slog.SetDefault(was)
	done()
	if !strings.Contains(logged.String(), "level=WARN") || !strings.Contains(logged.String(), "the sign-in's scratch folder was not fully removed") || !strings.Contains(logged.String(), "folder="+made) {
		t.Errorf("a scratch folder left is said as:\n%s", logged.String())
	}
}

// signInWorld is a root with its accounts' folder, and a ClaudeSignIn of
// account plan on it whose sign-in stands in for the CLI's: signIn, run with
// the folder; its sign-out succeeds, and what it says is dropped.
func signInWorld(t *testing.T, signIn func(folder string) error) (config.Paths, *ClaudeSignIn, *time.Time) {
	t.Helper()
	p := config.Paths{Root: t.TempDir()}
	at := time.Date(2026, 11, 14, 9, 30, 15, 0, time.UTC)
	c := &ClaudeSignIn{Paths: p, Account: "plan", Now: func() time.Time { return at }, Say: func(string) {}, Warn: func(string) {},
		SignIn:  func(_ context.Context, folder string) error { return signIn(folder) },
		SignOut: func(context.Context, string) error { return nil },
	}
	return p, c, &at
}

// noRun is a check that no run on the account is going which finds none.
func noRun() error { return nil }

// leaveLogin is a sign-in that leaves the folder's login file, of mode 0,
// which no open can read, and its state file a named pipe, which an open
// would wait on for ever.
func leaveLogin(folder string) error {
	if err := os.Remove(filepath.Join(folder, ".credentials.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.WriteFile(filepath.Join(folder, ".credentials.json"), nil, 0); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(folder, ".claude.json")); err == nil {
		return nil
	}
	return syscall.Mkfifo(filepath.Join(folder, ".claude.json"), 0o600)
}

// bounded is f, failed after a minute: code that opened a named pipe in the
// folder would wait on it for ever.
func bounded(t *testing.T, f func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(time.Minute):
		t.Fatal("the sign-in did not return within a minute: something opened a file of the account's folder")
	}
	return nil
}

// A sign-in that leaves the login file has its time recorded beside the
// folder, logins/claude/plan.signed-in, 0600, the time alone in RFC 3339 and
// UTC;
// a second sign-in, over the login there, replaces it; one that fails, one
// that leaves no login file, and one that leaves it as a named pipe, the
// first two after a sign-out of the earlier login that fails, record none and
// keep the earlier time, said by what the folder holds: the time where it
// holds its login file, and no login where it holds none. The logins folder
// holds the Claude logins folder alone, and that the account's folder, its
// lock, and its time alone. No path opens
// the login file or the state file: the one is of mode 0 and the other a
// named pipe no one reads, and each sign-in returns.
func TestASignInsTimeIsRecordedBesideTheFolder(t *testing.T) {
	var failWith error
	gone, piped := false, false
	p, c, at := signInWorld(t, func(folder string) error {
		switch {
		case failWith != nil:
			return failWith
		case gone:
			return os.Remove(filepath.Join(folder, ".credentials.json"))
		case piped:
			return syscall.Mkfifo(filepath.Join(folder, ".credentials.json"), 0o600)
		}
		return leaveLogin(folder)
	})
	recorded := func() string {
		t.Helper()
		raw, err := os.ReadFile(p.SignedIn("plan"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	var done SignInDone
	login := func() error {
		var err error
		done, err = c.Login(t.Context(), noRun)
		return err
	}
	if err := bounded(t, login); err != nil {
		t.Fatal(err)
	}
	if got := recorded(); got != "2026-11-14T09:30:15Z\n" || mode(t, p.SignedIn("plan")) != 0o600 || mode(t, p.Login("plan")) != os.ModeDir|0o700 || mode(t, p.ClaudeLogins()) != os.ModeDir|0o700 || mode(t, p.Logins()) != os.ModeDir|0o700 {
		t.Errorf("the time recorded %q, %v; the folders %v, %v, %v", got, mode(t, p.SignedIn("plan")), mode(t, p.Login("plan")), mode(t, p.ClaudeLogins()), mode(t, p.Logins()))
	}
	if want := (SignInDone{Account: "plan", Folder: p.Login("plan"), Login: filepath.Join(p.Login("plan"), ".credentials.json"), SignedIn: *at, AgainBy: "2026-12-09"}); done != want {
		t.Errorf("the sign-in's result: %+v, want %+v", done, want)
	}
	if signed, err := SignedIn(p, "plan"); err != nil || !signed.Equal(*at) {
		t.Errorf("the time read back: %s, %v", signed, err)
	}
	*at = at.Add(26 * 24 * time.Hour)
	if err := bounded(t, login); err != nil || recorded() != "2026-12-10T09:30:15Z\n" {
		t.Errorf("a second sign-in over the login: %v, %q", err, recorded())
	}
	for dir, want := range map[string][]string{p.Logins(): {"claude"}, p.ClaudeLogins(): {"plan", "plan.saasy-lock", "plan.signed-in"}} {
		entries, _ := os.ReadDir(dir)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		if !slices.Equal(names, want) {
			t.Errorf("%s holds more than the folder, its lock, and its time: %v", dir, names)
		}
	}
	*at = at.Add(time.Hour)
	// The earlier time is kept by a sign-out that fails, and said as what is
	// left where the folder holds its login file; where it holds none, the
	// account is said to have no login.
	c.SignOut = func(context.Context, string) error { return errors.New("exit status 1") }
	kept, none := "the one recorded before, 2026-12-10T09:30:15Z, stays", "the folder holds no login file now, so account plan has no login until a sign-in succeeds: run `saasy login claude plan` again"
	for _, c2 := range []struct {
		name, says string
		set        func()
	}{
		{"a sign-in that fails", kept, func() { failWith = errors.New("exit status 1") }},
		{"one that leaves no login file", none, func() { failWith, gone = nil, true }},
		{"one that leaves it a pipe", none, func() { gone, piped = false, true }},
	} {
		c2.set()
		err := bounded(t, login)
		if err == nil || !strings.Contains(err.Error(), "no sign-in time was recorded; "+c2.says) || recorded() != "2026-12-10T09:30:15Z\n" {
			t.Errorf("%s: %v, %q", c2.name, err, recorded())
		}
	}
	// A sign-in whose time cannot be written beside the folder.
	piped = false
	if err := os.Chmod(p.ClaudeLogins(), 0o500); err != nil {
		t.Fatal(err)
	}
	err := bounded(t, login)
	if err := os.Chmod(p.ClaudeLogins(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err == nil || !strings.Contains(err.Error(), "so the time recorded was not updated; the one recorded before, 2026-12-10T09:30:15Z, stays") || recorded() != "2026-12-10T09:30:15Z\n" {
		t.Errorf("a time that cannot be written: %v, %q", err, recorded())
	}
}

// A sign-in over a login signs it out first: refused while a run on the
// account holds its lock, naming the runs busy finds, or the lock's holder
// where it finds none, and while busy finds one with the lock free, before
// anything is made or signed out, the folder holding a login file or none;
// with no plain login file, the sign-in alone; over one, the sign-out and
// then the sign-in, in that order, the time the sign-out's login recorded
// gone before the sign-in starts and a new one written after. A sign-out
// that fails is said, naming claude.ai's page where the earlier login can be
// removed, and the sign-in runs. A sign-in that fails, or leaves no login
// file, after a sign-out writes no time and says the account has no login
// until a sign-in succeeds.
func TestASignInOverALoginSignsItOutFirst(t *testing.T) {
	var did []string
	var timeAtSignIn bool
	var failIn error
	keep := true
	p, c, at := signInWorld(t, func(folder string) error {
		_, err := os.Lstat(filepath.Join(filepath.Dir(folder), "plan.signed-in"))
		did, timeAtSignIn = append(did, "in"), err == nil
		if failIn != nil {
			return failIn
		}
		if !keep {
			return nil
		}
		return leaveLogin(folder)
	})
	// The sign-out takes the login file away, as Claude Code's does, where it
	// does not fail.
	var failOut error
	c.SignOut = func(_ context.Context, folder string) error {
		if folder != p.Login("plan") {
			t.Errorf("signed out %s", folder)
		}
		did = append(did, "out")
		if failOut != nil {
			return failOut
		}
		return os.Remove(filepath.Join(folder, ".credentials.json"))
	}
	var warned []string
	c.Warn = func(s string) { warned = append(warned, s) }
	busy := errors.New("run 0b5c of builder api is going")
	going := func() error { return busy }
	signIn := func(check func() error) (SignInDone, error) {
		t.Helper()
		did, warned = nil, nil
		var done SignInDone
		err := bounded(t, func() error {
			var err error
			done, err = c.Login(t.Context(), check)
			return err
		})
		return done, err
	}

	// running holds the account's lock as a run on it does.
	running := func() func() {
		t.Helper()
		release, err := ShareAccount(p, "plan")
		if err != nil {
			t.Fatal(err)
		}
		return release
	}

	// Refused with no folder yet, and nothing made but the lock the run holds.
	run := running()
	if _, err := signIn(going); !errors.Is(err, busy) || len(did) != 0 {
		t.Errorf("with a run going and no folder: %v, did %v", err, did)
	}
	if _, err := signIn(noRun); err == nil || !strings.Contains(err.Error(), "account plan's lock "+p.LoginLock("plan")+" is held, by a run on the account that has not yet claimed its ticket or by another sign-in or removal of it, so nothing was signed out or in") || len(did) != 0 {
		t.Errorf("with the lock held and no run named: %v, did %v", err, did)
	}
	if _, err := os.Lstat(p.Login("plan")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused sign-in made the account's folder: %v", err)
	}
	run()
	// Busy is asked with the lock free too, as a run that holds no share is
	// going: one of a saasy from before the lock, or one whose launch has
	// returned and whose end is not yet written. The lock is let go after.
	if _, err := signIn(going); !errors.Is(err, busy) || len(did) != 0 {
		t.Errorf("with the lock free and a run going: %v, did %v", err, did)
	}
	// No login file: the sign-in alone.
	done, err := signIn(noRun)
	if err != nil || !slices.Equal(did, []string{"in"}) || done.SignedOut || done.SignOutFailed != "" || len(warned) != 0 {
		t.Fatalf("a folder with no login file: %v, did %v, %+v, warned %q", err, did, done, warned)
	}
	first := *at
	// Refused with a login there, the lock held and free, nothing signed out
	// and the time kept.
	run = running()
	if _, err := signIn(going); !errors.Is(err, busy) || len(did) != 0 {
		t.Errorf("with a run going over a login: %v, did %v", err, did)
	}
	run()
	if _, err := signIn(going); !errors.Is(err, busy) || len(did) != 0 {
		t.Errorf("with a run going over a login, the lock free: %v, did %v", err, did)
	}
	if signed, err := SignedIn(p, "plan"); err != nil || !signed.Equal(first) {
		t.Errorf("a refused sign-in changed the time: %s, %v", signed, err)
	}
	// Over a login: out, then in, the time gone at the sign-in and new after.
	*at = at.Add(26 * 24 * time.Hour)
	done, err = signIn(noRun)
	if err != nil || !slices.Equal(did, []string{"out", "in"}) || timeAtSignIn || !done.SignedOut || done.SignOutFailed != "" || !done.SignedIn.Equal(*at) || len(warned) != 0 {
		t.Fatalf("over a login: %v, did %v, the time there at the sign-in %v, %+v, warned %q", err, did, timeAtSignIn, done, warned)
	}
	if signed, err := SignedIn(p, "plan"); err != nil || !signed.Equal(*at) {
		t.Errorf("the time after a sign-in over a login: %s, %v", signed, err)
	}
	// A login file that is a named pipe is no plain file: the sign-in alone.
	if err := os.Remove(filepath.Join(p.Login("plan"), ".credentials.json")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(p.Login("plan"), ".credentials.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if done, err := signIn(noRun); err != nil || !slices.Equal(did, []string{"in"}) || done.SignedOut {
		t.Errorf("a login file that is a named pipe: %v, did %v, %+v", err, did, done)
	}
	// A sign-out that fails: said, and the sign-in runs and records its time.
	failOut, *at = errors.New("exit status 1"), at.Add(time.Hour)
	done, err = signIn(noRun)
	if err != nil || !slices.Equal(did, []string{"out", "in"}) || done.SignedOut || done.SignOutFailed != "exit status 1" || !done.SignedIn.Equal(*at) {
		t.Errorf("a failed sign-out: %v, did %v, %+v", err, did, done)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "sign-out of the folder "+p.Login("plan")+" did not succeed (exit status 1)") || !strings.Contains(warned[0], "may stay live on the Claude account until it ends or you remove it on claude.ai (Settings > Account); the sign-in goes on") {
		t.Errorf("a failed sign-out is said as %q", warned)
	}
	// After a sign-out, a sign-in that fails, and one that leaves no login
	// file: no time, and the account said to have no login.
	// The stand-in's sign-out takes the login file away, so that a sign-in
	// that leaves none leaves the folder with none.
	c.SignOut = func(_ context.Context, folder string) error {
		did = append(did, "out")
		return os.Remove(filepath.Join(folder, ".credentials.json"))
	}
	for _, row := range []struct {
		name string
		set  func()
	}{
		{"a sign-in that fails", func() { failIn = errors.New("exit status 1") }},
		{"one that leaves no login file", func() { failIn, keep = nil, false }},
	} {
		if err := leaveLogin(p.Login("plan")); err != nil {
			t.Fatal(err)
		}
		if err := RecordSignIn(p, "plan", first); err != nil {
			t.Fatal(err)
		}
		row.set()
		_, err := signIn(noRun)
		if err == nil || !slices.Equal(did, []string{"out", "in"}) || !strings.Contains(err.Error(), "no sign-in time was recorded; the folder holds no login file now, so account plan has no login until a sign-in succeeds: run `saasy login claude plan` again") {
			t.Errorf("%s after a sign-out: %v, did %v", row.name, err, did)
		}
		if _, err := os.Lstat(p.SignedIn("plan")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s after a sign-out left a time: %v", row.name, err)
		}
	}
}

// A sign-in and a removal hold the account's lock alone from their start
// through the CLI's sign-out and sign-in, so that no run on the account
// starts meanwhile, and let it go at their end, whether they succeed or fail.
func TestASignInHoldsTheAccountsLockToItsEnd(t *testing.T) {
	var during []error
	var fail error
	p, c, _ := signInWorld(t, func(folder string) error {
		_, err := ShareAccount(config.Paths{Root: filepath.Dir(filepath.Dir(filepath.Dir(folder)))}, "plan")
		during = append(during, err)
		if fail != nil {
			return fail
		}
		return leaveLogin(folder)
	})
	c.SignOut = func(_ context.Context, folder string) error {
		_, err := ShareAccount(p, "plan")
		during = append(during, err)
		return nil
	}
	free := func(what string) {
		t.Helper()
		for _, err := range during {
			if !errors.Is(err, ErrAccountLocked) {
				t.Errorf("%s: a run took the account's lock during the CLI's call: %v", what, err)
			}
		}
		release, err := ShareAccount(p, "plan")
		if err != nil {
			t.Errorf("%s: the lock is not let go: %v", what, err)
			return
		}
		release()
		during = nil
	}
	for _, row := range []struct {
		name string
		fail error
		do   func() error
	}{
		{"a sign-in", nil, func() error { _, err := c.Login(t.Context(), noRun); return err }},
		{"a sign-in over a login", nil, func() error { _, err := c.Login(t.Context(), noRun); return err }},
		{"a sign-in that fails", errors.New("exit status 1"), func() error { _, err := c.Login(t.Context(), noRun); return err }},
		{"a removal", nil, func() error {
			if err := leaveLogin(p.Login("plan")); err != nil {
				return err
			}
			_, err := c.Remove(t.Context(), noRun)
			return err
		}},
		{"a removal that fails", nil, func() error { _, err := c.Remove(t.Context(), noRun); return err }},
	} {
		fail = row.fail
		err := bounded(t, row.do)
		if (err != nil) != (row.fail != nil || row.name == "a removal that fails") || len(during) == 0 && row.name != "a removal that fails" {
			t.Errorf("%s: %v, the CLI called %d times", row.name, err, len(during))
		}
		free(row.name)
	}
}

// stoppingChild is the variable that makes the test binary saasy signing in,
// or with stoppingRemove removing, account plan under <dir>/root through the
// stand-in runtime and CLI in the folder dir it names, on its own standard
// streams, its stop that of `saasy`'s own main, and its error printed on its
// standard output.
const (
	stoppingChild  = "SAASY_TEST_SIGN_OUT_STOPPED"
	stoppingRemove = "SAASY_TEST_SIGN_OUT_STOPPED_REMOVE"
)

// signOutStopped is the child stoppingChild names, which never returns.
func signOutStopped(dir string) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	b := ClaudeBoundary{Claude: filepath.Join(dir, "cli", "claude"), Runtime: policy.Runtime{Node: "/bin/sh", File: filepath.Join(dir, "runtime")},
		Home: "/Users/mayor", Root: "/Users/mayor/.saasy", Credentials: "/Users/mayor/.saasy/credentials", User: "mayor", Stdin: os.Stdin, Stdout: os.Stderr, Stderr: os.Stderr, tmpRoot: filepath.Join(dir, "tmp")}
	c := ClaudeSignIn{Paths: config.Paths{Root: filepath.Join(dir, "root")}, Account: "plan", SignIn: b.SignIn, SignOut: b.SignOut, Now: time.Now, Say: func(string) {}, Warn: func(string) {}}
	var err error
	if os.Getenv(stoppingRemove) != "" {
		_, err = c.Remove(ctx, noRun)
	} else {
		_, err = c.Login(ctx, noRun)
	}
	fmt.Println(err)
	os.Exit(0)
}

// A sign-out runs in a session of its own, so a stop reaches saasy's own
// group and not the runtime's: saasy, started in a group of its
// own, is sent SIGINT, as a Ctrl-C at the terminal sends it, or SIGTERM,
// during the sign-out, and its stop ends the runtime's group; the command
// ends with no sign-in, saying the earlier login may or may not have been
// ended, the time recorded and the login file left as they were, and a
// removal keeps the folder. The stand-in runtime does what the runtime does:
// it passes a stop on to the CLI it started and, once that has ended, exits 0,
// or 130. A sign-out the CLI itself was ended in by a signal, saasy not
// stopped, is one that failed: said, and the sign-in goes on.
func TestASignOutStoppedEndsTheSignIn(t *testing.T) {
	if dir := os.Getenv(stoppingChild); dir != "" {
		signOutStopped(dir)
	}
	for _, row := range []struct {
		name   string
		signal syscall.Signal
		exit   string
		remove bool
	}{
		{"a sign-in's sign-out, SIGINT, the runtime exiting 0", syscall.SIGINT, "0", false},
		{"a sign-in's sign-out, SIGTERM, the runtime exiting 130", syscall.SIGTERM, "130", false},
		{"a removal's sign-out, SIGINT, the runtime exiting 0", syscall.SIGINT, "0", true},
	} {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		p := config.Paths{Root: filepath.Join(dir, "root")}
		if err := os.Mkdir(p.Root, 0o700); err != nil {
			t.Fatal(err)
		}
		folder, err := MakeLoginFolder(p, "plan")
		if err != nil {
			t.Fatal(err)
		}
		at := time.Date(2026, 11, 14, 9, 30, 15, 0, time.UTC)
		if err := leaveLogin(folder); err != nil {
			t.Fatal(err)
		}
		if err := RecordSignIn(p, "plan", at); err != nil {
			t.Fatal(err)
		}
		record := filepath.Join(dir, "record")
		runtime := "shift 3\n\"$@\" &\nchild=$!\ntrap 'kill -TERM \"$child\" 2>/dev/null; wait \"$child\"; exit " + row.exit + "' INT TERM\nwait \"$child\"\n"
		cli := "#!/bin/sh\necho \"$2\" >> '" + record + "/did'\n[ \"$2\" = logout ] && : > '" + record + "/out' && exec sleep 30\n"
		for path, body := range map[string]string{filepath.Join(dir, "runtime"): runtime, filepath.Join(dir, "cli", "claude"): cli} {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		for _, sub := range []string{record, filepath.Join(dir, "tmp")} {
			if err := os.Mkdir(sub, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		saasy := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestASignOutStoppedEndsTheSignIn$")
		saasy.Env = append(os.Environ(), stoppingChild+"="+dir)
		if row.remove {
			saasy.Env = append(saasy.Env, stoppingRemove+"=1")
		}
		saasy.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		var said strings.Builder
		saasy.Stdout = &said
		if err := saasy.Start(); err != nil {
			t.Fatal(err)
		}
		for _, err := os.Lstat(filepath.Join(record, "out")); err != nil; _, err = os.Lstat(filepath.Join(record, "out")) {
			if ctx.Err() != nil {
				t.Fatalf("%s: the sign-out did not start", row.name)
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err := syscall.Kill(-saasy.Process.Pid, row.signal); err != nil {
			t.Fatal(err)
		}
		err = saasy.Wait()
		cancel()
		did, _ := os.ReadFile(filepath.Join(record, "did"))
		stop := "so no sign-in was started, and its earlier login may or may not have been ended: run `saasy login claude plan` again"
		if row.remove {
			stop = "so the folder and its sign-in time are kept as they were, and its login may or may not have been ended: run `saasy login claude plan --remove` again"
		}
		if err != nil || !strings.Contains(said.String(), "sign-out of the folder "+folder+" was stopped (") || !strings.Contains(said.String(), stop) || string(did) != "logout\n" {
			t.Errorf("%s: %v, did %q, said %q", row.name, err, did, said.String())
		}
		if signed, err := SignedIn(p, "plan"); err != nil || !signed.Equal(at) {
			t.Errorf("%s: the time recorded is %s, %v", row.name, signed, err)
		}
		if !holdsLogin(folder) {
			t.Errorf("%s: the login file is gone", row.name)
		}
		if _, err := os.Lstat(p.SignedOut("plan")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: a sign-out's time was written: %v", row.name, err)
		}
	}

	// The CLI's own end by a signal, saasy not stopped.
	var exit *exec.ExitError
	if err := exec.Command("/bin/sh", "-c", "kill -INT $$").Run(); !errors.As(err, &exit) || !exit.Sys().(syscall.WaitStatus).Signaled() {
		// A signal this test was started with ignored is ignored by the shell
		// too, which then ends well: nothing is shown by it.
		t.Logf("SIGINT does not end a shell here (%v): the last row is not tried", err)
		return
	}
	var did []string
	p, c, at := signInWorld(t, func(folder string) error { did = append(did, "in"); return leaveLogin(folder) })
	if _, err := c.Login(t.Context(), noRun); err != nil {
		t.Fatal(err)
	}
	*at = at.Add(time.Hour)
	c.SignOut = func(context.Context, string) error {
		did = append(did, "out")
		return exec.Command("/bin/sh", "-c", "kill -INT $$").Run()
	}
	did = nil
	_, err := c.Login(t.Context(), noRun)
	if signed, _ := SignedIn(p, "plan"); err != nil || !slices.Equal(did, []string{"out", "in"}) || !signed.Equal(*at) {
		t.Errorf("a sign-out the CLI was ended in by SIGINT: %v, did %v, the time %s", err, did, signed)
	}
}

// A sign-out that ends well and leaves the folder's login file is said, its
// sign-in time removed and its own time written beside the folder; a sign-in
// that then fails says the time recorded is none, and the folder is said to
// need a sign-in after its sign-out, not as one signed in by hand. A sign-in
// that succeeds takes the sign-out's time away.
func TestASignOutThatLeavesTheLoginFileIsSaid(t *testing.T) {
	var fail error
	p, c, at := signInWorld(t, func(folder string) error {
		if fail != nil {
			return fail
		}
		return leaveLogin(folder)
	})
	if _, err := c.Login(t.Context(), noRun); err != nil {
		t.Fatal(err)
	}
	var warned []string
	c.Warn = func(s string) { warned = append(warned, s) }
	fail, *at = errors.New("exit status 1"), at.Add(time.Hour)
	_, err := c.Login(t.Context(), noRun)
	if err == nil || !strings.Contains(err.Error(), "no sign-in time was recorded; none is recorded") {
		t.Errorf("a sign-in failing after a sign-out that left the login file: %v", err)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "sign-out of the folder "+p.Login("plan")+" ended well and left its .credentials.json there, so whether its earlier login was ended is not known; the sign-in goes on") {
		t.Errorf("the login file left is said as %q", warned)
	}
	if out, err := readTime(p.SignedOut("plan"), "the sign-out time"); err != nil || !out.Equal(*at) {
		t.Errorf("the sign-out's time: %s, %v", out, err)
	}
	signedOutAt := "account anthropic.plan needs a sign-in: `saasy login claude` signed its folder's login out at " + at.Format(time.RFC3339) + " with no sign-in recorded after it, though the folder holds a .credentials.json"
	if st := LookAtSignIn(p, "plan", *at); !st.LoginFile || !st.SignedIn.IsZero() || !strings.Contains(st.Warning, signedOutAt) || strings.Contains(st.Warning, "signed in by hand") {
		t.Errorf("a folder signed out with its login file left: %+v", st)
	}
	// A sign-in time the sign-out could not remove, older than its mark, does
	// not hide it; one recorded after it does.
	for _, row := range []struct {
		signed time.Time
		warns  bool
	}{{at.Add(-time.Hour), true}, {*at, false}, {at.Add(time.Minute), false}} {
		if err := RecordSignIn(p, "plan", row.signed); err != nil {
			t.Fatal(err)
		}
		if st := LookAtSignIn(p, "plan", *at); strings.Contains(st.Warning, signedOutAt) != row.warns {
			t.Errorf("a sign-in time of %s beside a sign-out at %s: %+v", row.signed, *at, st)
		}
	}
	if err := os.Remove(p.SignedIn("plan")); err != nil {
		t.Fatal(err)
	}
	fail = nil
	if _, err := c.Login(t.Context(), noRun); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p.SignedOut("plan")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a sign-in that succeeds left the sign-out's time: %v", err)
	}
}

// A sign-in whose CLI ends well and leaves the login file it found, as a
// Ctrl-C at the browser's wait leaves it, the runtime exiting 0, records no
// time and says so, the earlier time kept; one that writes the file again in
// place, its modification time moved, records its time. The file is looked
// at by its entry, never opened.
func TestASignInThatLeavesTheLoginFileAsItWasRecordsNoTime(t *testing.T) {
	var write func(folder string) error
	p, c, at := signInWorld(t, func(folder string) error { return write(folder) })
	write = leaveLogin
	if _, err := c.Login(t.Context(), noRun); err != nil {
		t.Fatal(err)
	}
	first := *at
	// The earlier login stays where its sign-out fails.
	c.SignOut = func(context.Context, string) error { return errors.New("exit status 1") }
	*at = at.Add(time.Hour)
	write = func(string) error { return nil }
	_, err := c.Login(t.Context(), noRun)
	if err == nil || !strings.Contains(err.Error(), "Claude Code's sign-in ended, and the folder "+p.Login("plan")+"'s .credentials.json is the one it held as the sign-in started, so no sign-in was seen to finish, as when it is stopped; no sign-in time was recorded; the one recorded before, "+first.Format(time.RFC3339)+", stays") {
		t.Errorf("a sign-in that leaves the login file as it was: %v", err)
	}
	if signed, err := SignedIn(p, "plan"); err != nil || !signed.Equal(first) {
		t.Errorf("the time after it: %s, %v", signed, err)
	}
	write = func(folder string) error {
		return os.Chtimes(filepath.Join(folder, ".credentials.json"), time.Time{}, time.Now().Add(time.Minute))
	}
	if done, err := c.Login(t.Context(), noRun); err != nil || !done.SignedIn.Equal(*at) {
		t.Errorf("a sign-in that writes the login file in place: %+v, %v", done, err)
	}
}

// The logins folder, its Claude logins folder, and the account's folder are
// made 0700 where missing, from saasy's root down, and any found as a link,
// or as a file, is refused, named, and left as it is.
func TestTheLoginFolderIsMadeAndALinkOrAFileRefused(t *testing.T) {
	for name, c := range map[string]struct {
		plant func(p config.Paths) error
		at    func(p config.Paths) string
	}{
		"the logins folder as a link": {func(p config.Paths) error { return os.Symlink(t.TempDir(), p.Logins()) }, config.Paths.Logins},
		"the logins folder as a file": {func(p config.Paths) error { return os.WriteFile(p.Logins(), nil, 0o600) }, config.Paths.Logins},
		"the Claude logins folder as a link": {func(p config.Paths) error {
			if err := os.Mkdir(p.Logins(), 0o700); err != nil {
				return err
			}
			return os.Symlink(t.TempDir(), p.ClaudeLogins())
		}, config.Paths.ClaudeLogins},
		"the account's folder as a link": {func(p config.Paths) error {
			if err := os.MkdirAll(p.ClaudeLogins(), 0o700); err != nil {
				return err
			}
			return os.Symlink(t.TempDir(), p.Login("plan"))
		}, func(p config.Paths) string { return p.Login("plan") }},
		"the account's folder as a file": {func(p config.Paths) error {
			if err := os.MkdirAll(p.ClaudeLogins(), 0o700); err != nil {
				return err
			}
			return os.WriteFile(p.Login("plan"), nil, 0o600)
		}, func(p config.Paths) string { return p.Login("plan") }},
	} {
		p := config.Paths{Root: t.TempDir()}
		if err := c.plant(p); err != nil {
			t.Fatal(err)
		}
		before := mode(t, c.at(p))
		if _, err := MakeLoginFolder(p, "plan"); err == nil || !strings.Contains(err.Error(), c.at(p)) || mode(t, c.at(p)) != before {
			t.Errorf("%s: %v", name, err)
		}
	}
	p := config.Paths{Root: t.TempDir()}
	if folder, err := MakeLoginFolder(p, "plan"); err != nil || folder != p.Login("plan") || mode(t, p.Logins()) != os.ModeDir|0o700 || mode(t, p.ClaudeLogins()) != os.ModeDir|0o700 || mode(t, folder) != os.ModeDir|0o700 {
		t.Errorf("the folders made: %s, %v", folder, err)
	}
}

// --remove is refused while a run on the account holds its lock or busy finds
// one, nothing signed out; otherwise it signs the folder out and removes it
// and its time; a sign-out that fails or that saasy was stopped during keeps
// both, and so does a folder that cannot be removed whole, its error naming
// nothing a session left in it; a folder with no plain login file is removed
// with no sign-out. No path opens the login file or the state file.
func TestARemovedLoginIsSignedOutFirst(t *testing.T) {
	p, c, _ := signInWorld(t, leaveLogin)
	login := func() error { _, err := c.Login(t.Context(), noRun); return err }
	if err := bounded(t, login); err != nil {
		t.Fatal(err)
	}
	var removal Removal
	remove := func() error {
		var err error
		removal, err = c.Remove(t.Context(), func() error { return nil })
		return err
	}
	signedOut := 0
	var outErr error
	c.SignOut = func(_ context.Context, folder string) error {
		signedOut++
		if folder != p.Login("plan") {
			t.Errorf("signed out %s", folder)
		}
		return outErr
	}
	kept := func(what string) {
		t.Helper()
		for _, path := range []string{p.Login("plan"), p.SignedIn("plan"), filepath.Join(p.Login("plan"), ".credentials.json")} {
			if _, err := os.Lstat(path); err != nil {
				t.Errorf("%s: %s is gone: %v", what, path, err)
			}
		}
	}
	busy := errors.New("run 0b5c of builder api is going")
	run, err := ShareAccount(p, "plan")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Remove(t.Context(), func() error { return busy }); !errors.Is(err, busy) || signedOut != 0 {
		t.Errorf("with a run going: %v, signed out %d times", err, signedOut)
	}
	run()
	if _, err := c.Remove(t.Context(), func() error { return busy }); !errors.Is(err, busy) || signedOut != 0 {
		t.Errorf("with a run going, the lock free: %v, signed out %d times", err, signedOut)
	}
	kept("with a run going")
	// A sign-out saasy was stopped during keeps the folder, said as stopped.
	ctx, cancel := context.WithCancel(t.Context())
	c.SignOut = func(context.Context, string) error { signedOut++; cancel(); return context.Canceled }
	if _, err := c.Remove(ctx, noRun); err == nil || !strings.Contains(err.Error(), "sign-out of the folder "+p.Login("plan")+" was stopped (context canceled), so the folder and its sign-in time are kept as they were, and its login may or may not have been ended") || signedOut != 1 {
		t.Errorf("a sign-out stopped: %v, signed out %d times", err, signedOut)
	}
	kept("after a stopped sign-out")
	c.SignOut = func(_ context.Context, folder string) error {
		signedOut++
		if folder != p.Login("plan") {
			t.Errorf("signed out %s", folder)
		}
		return outErr
	}
	signedOut, outErr = 0, errors.New("exit status 1")
	if err := bounded(t, remove); err == nil || !strings.Contains(err.Error(), "kept as they were") || !strings.Contains(err.Error(), "`saasy login claude plan --remove` again") || signedOut != 1 {
		t.Errorf("a failed sign-out: %v, signed out %d times", err, signedOut)
	}
	kept("after a failed sign-out")

	// A folder a session left in a lock's name, named with a control
	// character and a token's form, holding a file, and closed to its owner.
	outErr = nil
	token := "sk-ant-" + "oat01-" + strings.Repeat("Q", 40)
	left := filepath.Join(p.Login("plan"), ".oauth_refresh.lock", "\x1b[2J"+token)
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(left, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(left, 0o700) })
	err = bounded(t, remove)
	if err == nil || strings.Contains(err.Error(), "\x1b") || strings.Contains(err.Error(), "sk-ant-") || !strings.Contains(err.Error(), "folder "+p.Login("plan")+" was signed out, and could not be removed whole (") || !strings.Contains(err.Error(), "what is left of it is kept, and so is its sign-in time") || signedOut != 2 {
		t.Errorf("a folder that cannot be removed whole: %q, signed out %d times", err, signedOut)
	}
	for _, path := range []string{p.Login("plan"), p.SignedIn("plan")} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("after a folder that cannot be removed whole: %s is gone: %v", path, err)
		}
	}
	if err := os.Chmod(left, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Dir(left)); err != nil {
		t.Fatal(err)
	}

	if err := bounded(t, login); err != nil {
		t.Fatal(err)
	}
	if err := bounded(t, remove); err != nil || signedOut != 3 || removal != (Removal{Account: "plan", Folder: p.Login("plan"), TimeFile: p.SignedIn("plan"), SignOutFile: p.SignedOut("plan"), SignedOut: true}) {
		t.Fatalf("a sign-out: %v, signed out %d times, %+v", err, signedOut, removal)
	}
	gone := func(what string) {
		t.Helper()
		for _, path := range []string{p.Login("plan"), p.SignedIn("plan")} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s: %s is left: %v", what, path, err)
			}
		}
	}
	gone("after a sign-out")

	// A folder whose login file is a named pipe has no plain login file.
	if err := bounded(t, login); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(p.Login("plan"), ".credentials.json")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(p.Login("plan"), ".credentials.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := bounded(t, remove); err != nil || signedOut != 3 || removal.SignedOut {
		t.Errorf("a folder with no plain login file: %v, signed out %d times, %+v", err, signedOut, removal)
	}
	gone("with no plain login file")
}

// The warning that a subscription account needs a sign-in, on the clock it
// is given: none before 25 days after the recorded sign-in; from then on, and
// with none recorded, one naming the command; a folder with no login file
// needs one too, and so does one whose time file does not read, said with
// why; and the login file looked at by its entry, never opened.
func TestASignInIsDueTwentyFiveDaysAfterTheLast(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	folder, err := MakeLoginFolder(p, "plan")
	if err != nil {
		t.Fatal(err)
	}
	if st := LookAtSignIn(p, "plan", time.Now()); st.LoginFile || !strings.Contains(st.Warning, "holds no .credentials.json") || !strings.Contains(st.Warning, "`saasy login claude plan`") {
		t.Errorf("a folder with no login file: %+v", st)
	}
	if err := syscall.Mkfifo(filepath.Join(folder, ".credentials.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := LookAtSignIn(p, "plan", time.Now()); st.LoginFile {
		t.Errorf("a login file that is a pipe is taken for a plain file: %+v", st)
	}
	if err := os.Remove(filepath.Join(folder, ".credentials.json")); err != nil {
		t.Fatal(err)
	}
	if err := leaveLogin(folder); err != nil {
		t.Fatal(err)
	}
	signed := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	if st := LookAtSignIn(p, "plan", signed); !st.LoginFile || !st.SignedIn.IsZero() || !strings.Contains(st.Warning, "account anthropic.plan needs a sign-in: no sign-in recorded") || !strings.Contains(st.Warning, "`saasy login claude plan`") {
		t.Errorf("no sign-in recorded: %+v", st)
	}
	if err := RecordSignIn(p, "plan", signed); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		after time.Duration
		warns bool
	}{{0, false}, {SignInDue - time.Second, false}, {SignInDue, true}, {40 * 24 * time.Hour, true}} {
		st := LookAtSignIn(p, "plan", signed.Add(c.after))
		if !st.SignedIn.Equal(signed) || (st.Warning != "") != c.warns || c.warns && (!strings.Contains(st.Warning, "last signed in 2026-11-01T08:00:00Z") || !strings.Contains(st.Warning, "`saasy login claude plan`")) {
			t.Errorf("%s after the sign-in: %+v", c.after, st)
		}
	}
	for form := range testutil.UnreadTimeFiles(t, p.SignedIn("plan")) {
		if st := LookAtSignIn(p, "plan", signed); st.Unread == "" || !st.SignedIn.IsZero() || !strings.Contains(st.Warning, "account anthropic.plan needs a sign-in: its recorded sign-in could not be read (the sign-in time "+p.SignedIn("plan")) || !strings.Contains(st.Warning, "`saasy login claude plan`") {
			t.Errorf("a time file %s: %+v", form, st)
		}
	}
}
