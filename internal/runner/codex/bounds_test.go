package codex

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
)

// wrap puts a shell script in place of the program at path: lines first, in
// which $0.orig names the program, kept beside it, then the program.
func wrap(t *testing.T, path, lines string) {
	t.Helper()
	if err := os.Rename(path, path+".orig"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+lines+"\nexec \"$0.orig\" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// gone reports whether the process whose ID the file pid holds has ended,
// given a moment to be reaped.
func gone(t *testing.T, pid string) bool {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimSpace(read(pid)))
	if err != nil {
		t.Fatalf("no process's ID in %s: %v", pid, err)
	}
	for until := time.Now().Add(2 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if errors.Is(syscall.Kill(n, 0), syscall.ESRCH) {
			return true
		}
	}
	_ = syscall.Kill(n, syscall.SIGKILL)
	return false
}

// since is how long ago the file at path was last written.
func since(t *testing.T, path string) time.Duration {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return time.Since(info.ModTime())
}

func shortened(t *testing.T, v *time.Duration, to time.Duration) {
	t.Helper()
	was := *v
	*v = to
	t.Cleanup(func() { *v = was })
}

// A launch refused before its broker starts makes no Codex call: off macOS, a
// pinned Codex relative (a file there all the same), missing, or a folder, a
// pinned Node that fails its check, and an account's name empty or ../x.
func TestARefusedCodexLaunchStartsNothing(t *testing.T) {
	for name, change := range map[string]func(l *Launcher, spec *runner.RunSpec){
		"off macOS":                 func(l *Launcher, _ *runner.RunSpec) { l.OS = "linux" },
		"a relative Codex":          func(l *Launcher, _ *runner.RunSpec) { l.Codex = "fake_test.go" },
		"a missing Codex":           func(l *Launcher, _ *runner.RunSpec) { l.Codex = filepath.Join(t.TempDir(), "codex") },
		"a Codex that is a folder":  func(l *Launcher, _ *runner.RunSpec) { l.Codex = t.TempDir() },
		"a pinned Node that is not": func(l *Launcher, _ *runner.RunSpec) { l.Node = filepath.Join(t.TempDir(), "node") },
		"no account's name":         func(_ *Launcher, spec *runner.RunSpec) { spec.Account = "" },
		"an account's name of ../x": func(_ *Launcher, spec *runner.RunSpec) { spec.Account = "../x" },
	} {
		l, spec, record, fb := fixture(t)
		change(l, &spec)
		if _, err := l.Launch(t.Context(), spec); err == nil || started(t, record, fb) {
			t.Errorf("%s: %v; something started: %v", name, err, started(t, record, fb))
		}
	}
}

// The managed configuration looked for, for a given user.
func TestTheManagedConfigLookedForIsCodexsFive(t *testing.T) {
	want := []string{"/etc/codex/config.toml", "/etc/codex/requirements.toml", "/etc/codex/managed_config.toml",
		"/Library/Managed Preferences/com.openai.codex.plist", "/Library/Managed Preferences/mayor/com.openai.codex.plist"}
	if got := managedConfig("mayor"); !slices.Equal(got, want) {
		t.Errorf("looked for %q", got)
	}
}

// A run directory already holding any of the folders a launch makes is
// refused.
func TestARunDirectoryHoldingAFolderOfTheLaunchsIsRefused(t *testing.T) {
	for _, name := range []string{"codex-home", "home", "start", "bin"} {
		l, spec, _, _ := fixture(t)
		if err := os.MkdirAll(filepath.Join(spec.RunDir, name), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "cannot be made new") {
			t.Errorf("a run directory holding %s/: %v", name, err)
		}
	}
}

// A file or a link already at the guard's preset refuses the launch, and the
// link's target is left as it was.
func TestAFileOrALinkAtTheGuardsPresetRefusesTheLaunch(t *testing.T) {
	for name, put := range map[string]func(path, target string) error{
		"a file": func(path, _ string) error { return os.WriteFile(path, nil, 0o600) },
		"a link": func(path, target string) error { return os.Symlink(target, path) },
	} {
		l, spec, _, _ := fixture(t)
		target := filepath.Join(t.TempDir(), "target")
		if err := os.WriteFile(target, []byte("mine\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(spec.RunDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := put(filepath.Join(spec.RunDir, "guard-preset.json"), target); err != nil {
			t.Fatal(err)
		}
		if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "writing the guard's preset") || read(target) != "mine\n" {
			t.Errorf("%s at the preset: %v; its target holds %q", name, err, read(target))
		}
	}
}

// Core dumps are off before the broker is started, and a launch that cannot
// turn them off starts none; the broker's bound is the session's limit and an
// hour.
func TestTheBrokerStartsWithCoreDumpsOffAndAnHourPastTheLimit(t *testing.T) {
	was := noCoreDumps
	t.Cleanup(func() { noCoreDumps = was })
	var order []string
	noCoreDumps = func() error { order = append(order, "core dumps off"); return nil }
	l, spec, _, _ := fixture(t)
	var bound time.Duration
	start := l.startBroker
	l.startBroker = func(ctx context.Context, s broker.Setup) (proxy, error) {
		order, bound = append(order, "the broker"), s.Bound
		return start(ctx, s)
	}
	spec.Limits.Timeout = 30 * time.Minute
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(order, []string{"core dumps off", "the broker"}) || bound != 90*time.Minute {
		t.Errorf("in order %q, the broker's bound %s", order, bound)
	}
	noCoreDumps = func() error { return errors.New("no") }
	l, spec, record, fb := fixture(t)
	if _, err := l.Launch(t.Context(), spec); err == nil || started(t, record, fb) {
		t.Errorf("with core dumps left on: %v", err)
	}
}

// Codex's own environment is its six names, as the runtime is handed them; its
// two temp folders are side by side and gone after the launch.
func TestCodexsOwnEnvironmentIsItsSixNames(t *testing.T) {
	l, spec, _, fb := fixture(t)
	seen := t.TempDir()
	wrap(t, l.Sandbox, "env > '"+filepath.Join(seen, "codex-env")+"'")
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	env := codexEnvOf(t, seen)
	tmp, runtimeTmp := env["CLAUDE_CODE_TMPDIR"], env["TMPDIR"]
	want := map[string]string{"PATH": "/usr/bin:/bin:/usr/sbin:/sbin", "HOME": filepath.Join(spec.RunDir, "home"), "TMPDIR": runtimeTmp,
		"CLAUDE_CODE_TMPDIR": tmp, "CODEX_HOME": filepath.Join(spec.RunDir, "codex-home"), "CODEX_CA_CERTIFICATE": fb.ca}
	if !maps.Equal(env, want) {
		t.Errorf("Codex's environment %v", env)
	}
	if filepath.Dir(tmp) != l.tmpRoot || filepath.Dir(runtimeTmp) != l.tmpRoot || !strings.HasPrefix(filepath.Base(tmp), "sv-") || !strings.HasPrefix(filepath.Base(runtimeTmp), "sr-") {
		t.Errorf("the temp folders %s and %s, not side by side in %s", tmp, runtimeTmp, l.tmpRoot)
	}
	for _, dir := range []string{tmp, runtimeTmp} {
		if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is there after the launch: %v", dir, err)
		}
	}
}

// The commands' environment: the preset's, the Builder's, and git's; the run's
// home and temp folder; the commit's names and the ticket; the bridge's folder
// with a bridge alone; and a PATH of the run's bin/, then saasy's absolute PATH
// with the developer tools just ahead of /usr/bin.
func TestTheCommandsEnvironmentIsTheRunsOwn(t *testing.T) {
	t.Setenv("PATH", "/opt/tools:relative:/usr/bin:/bin")
	l := &Launcher{ToolDir: func(context.Context) (string, error) { return "/Developer/usr/bin", nil }}
	w := &work{tmp: "/tmp/sv-1", preset: policy.Preset{Env: map[string]string{"GOFLAGS": "-mod=mod"}}}
	for _, bridged := range []bool{true, false} {
		spec := runner.RunSpec{Ticket: testTicket, AuthorName: "Mayor", AuthorEmail: "mayor@example.invalid", ExtraEnv: map[string]string{"EXTRA": "1"}}
		if bridged {
			spec.BridgeToken = testBridge
		}
		env, err := l.commandsEnv(t.Context(), spec, w, "/r")
		want := map[string]string{"GOFLAGS": "-mod=mod", "EXTRA": "1", "HOME": "/r/home", "TMPDIR": "/tmp/sv-1", "TMPPREFIX": "/tmp/sv-1/zsh",
			"GIT_AUTHOR_NAME": "Mayor", "GIT_COMMITTER_NAME": "Mayor", "GIT_AUTHOR_EMAIL": "mayor@example.invalid", "GIT_COMMITTER_EMAIL": "mayor@example.invalid",
			"SAASY_TICKET": testTicket, "PATH": "/r/bin:/opt/tools:/Developer/usr/bin:/usr/bin:/bin"}
		maps.Copy(want, runner.GitEnv())
		if bridged {
			want["SAASY_BRIDGE_DIR"] = "/r/bridge"
		}
		if err != nil || !maps.Equal(env, want) {
			t.Errorf("with a bridge %v: %v, %v", bridged, env, err)
		}
	}
}

// A naming of the runtime the broker refuses fails the launch, and the
// session's group is killed: a waiting session does not hold it.
func TestARuntimeTheBrokerRefusesKillsTheSessionsGroup(t *testing.T) {
	l, spec, record, fb := fixture(t)
	plant(t, record, "wait", "1")
	fb.refuse = errors.New("not the socket's peer")
	began := time.Now()
	_, err := l.Launch(t.Context(), spec)
	if err == nil || !strings.Contains(err.Error(), "naming the runtime to the broker") || time.Since(began) > 20*time.Second {
		t.Errorf("after %s: %v", time.Since(began), err)
	}
	if len(fb.pids) != 1 || !errors.Is(syscall.Kill(-fb.pids[0], 0), syscall.ESRCH) {
		t.Errorf("the session's group %v is not gone", fb.pids)
	}
}

// A prompt-input or execpolicy call past its bound, 60 seconds unless a test
// shortens it, or one that cannot start, is the launch's error, not an
// untrusted end.
func TestAProofCallPastItsBoundOrNotStartedIsTheLaunchsError(t *testing.T) {
	if proofTimeout != 60*time.Second {
		t.Errorf("the proofs' bound is %s, want 60s", proofTimeout)
	}
	shortened(t, &proofTimeout, 3*time.Second)
	breakRuntime := `"$0.orig" "$@"; s=$?; chmod 644 '{srt}'; exit $s`
	for name, c := range map[string]struct{ program, lines, says string }{
		"prompt-input past its bound": {"codex", `case "$*" in *prompt-input*) exec sleep 60;; esac`, "did not finish in 3s"},
		"execpolicy past its bound":   {"codex", `case "$*" in *execpolicy*) exec sleep 60;; esac`, "did not finish in 3s"},
		"prompt-input not started":    {"saasy", `if [ "$1" = confine-check ]; then ` + breakRuntime + `; fi`, "permission denied"},
		"execpolicy not started":      {"codex", `case "$*" in *app-server*) ` + breakRuntime + `;; esac`, "permission denied"},
	} {
		l, spec, _, _ := fixture(t)
		wrap(t, map[string]string{"codex": l.Codex, "saasy": l.Saasy}[c.program], strings.ReplaceAll(c.lines, "{srt}", l.Sandbox))
		res, err := l.Launch(t.Context(), spec)
		if err == nil || errors.Is(err, errUntrusted) || res.End != "" || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v; ended %q", name, err, res.End)
		}
	}
}

// A boundary check past its bound has its group killed, though it ignores
// TERM and USR2, and is the launch's error, saying so, not an untrusted end;
// one that exits other than 0 within its bound is untrusted.
func TestABoundaryCheckPastItsBoundHasItsGroupKilled(t *testing.T) {
	shortened(t, &proofTimeout, 2*time.Second)
	l, spec, record, _ := fixture(t)
	pid := filepath.Join(record, "check-pid")
	wrap(t, l.Saasy, `if [ "$1" = confine-check ]; then trap '' TERM USR2; sh -c 'echo $$ > `+pid+`; exec sleep 60' & wait; fi`)
	began := time.Now()
	res, err := l.Launch(t.Context(), spec)
	if err == nil || time.Since(began) > 6*time.Second || !gone(t, pid) {
		t.Errorf("after %s: %v; want the check's group killed at its bound", time.Since(began), err)
	}
	if err == nil || errors.Is(err, errUntrusted) || res.End != "" || !strings.Contains(err.Error(), "the boundary check did not finish in 2s") {
		t.Errorf("a check past its bound: %v; ended %q; want the launch's error", err, res.End)
	}
	l, spec, _, _ = fixture(t)
	wrap(t, l.Saasy, `if [ "$1" = confine-check ]; then "$0.orig" "$@"; exit 3; fi`)
	if res, err := l.Launch(t.Context(), spec); !errors.Is(err, errUntrusted) || !strings.Contains(err.Error(), proofBoundary) || res.End != runner.EndUntrusted {
		t.Errorf("a check that exited 3: %v; ended %q", err, res.End)
	}
}

// A proof call keeps a MiB of its output and of its error, and what it left
// in its group is killed about 2 seconds after it ended.
func TestAProofCallKeepsAMiBOfEachStreamAndKillsWhatItLeft(t *testing.T) {
	l, _, _, _ := fixture(t)
	b := boxed{runtime: policy.Runtime{File: l.Sandbox}, settings: "unused", saasy: l.Saasy, from: t.TempDir(),
		confined: policy.Confined{Outside: os.Getpid(), Closed: t.TempDir()},
		env:      []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + t.TempDir(), "CLAUDE_CODE_TMPDIR=" + t.TempDir()}}
	for printed, kept := range map[int]int{1048576: 1048576, 1048577: 1048576} {
		n := strconv.Itoa(printed)
		_, out, errOut, err := b.call(t.Context(), t.TempDir(), nil, "/bin/sh", "-c", "head -c "+n+" /dev/zero | tr '\\0' o; head -c "+n+" /dev/zero | tr '\\0' e >&2")
		if err != nil || len(out) != kept || len(errOut) != kept || strings.Trim(out, "o") != "" || strings.Trim(errOut, "e") != "" {
			t.Errorf("%d bytes printed on each: %d and %d kept, %v", printed, len(out), len(errOut), err)
		}
	}
	pid := filepath.Join(t.TempDir(), "pid")
	began := time.Now()
	if _, _, _, err := b.call(t.Context(), t.TempDir(), nil, "/bin/sh", "-c", "sleep 30 >/dev/null 2>&1 & echo $! > "+pid); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took < 1900*time.Millisecond || took > 6*time.Second || !gone(t, pid) {
		t.Errorf("the call returned after %s; want what it left killed about 2s after it ended", took)
	}
}

// The app server is untrusted, naming the hooks' proof, where it cannot be
// started, exits before a request, answers one list alone, or answers after 8
// MiB of other lines.
func TestAnAppServerThatDoesNotAnswerBothIsUntrusted(t *testing.T) {
	noise := func(n int) string {
		return `case "$*" in *app-server*) head -c ` + strconv.Itoa(n-1) + ` /dev/zero | tr '\0' x; echo; exec "$0.orig" "$@";; esac`
	}
	for name, lines := range map[string]string{
		"not started":           `case "$*" in *prompt-input*) "$0.orig" "$@"; s=$?; chmod 644 '{srt}'; exit $s;; esac`,
		"gone before a request": `case "$*" in *app-server*) exit 0;; esac`,
		"one list answered":     `case "$*" in *app-server*) read a; read b; read c; read d; echo '{"id":2,"result":{"data":[]}}'; exit 0;; esac`,
		"answers after 8 MiB":   noise(8388608),
	} {
		l, spec, _, _ := fixture(t)
		wrap(t, l.Codex, strings.ReplaceAll(lines, "{srt}", l.Sandbox))
		if res, err := l.Launch(t.Context(), spec); !errors.Is(err, errUntrusted) || !strings.Contains(err.Error(), proofHooks) || res.End != runner.EndUntrusted {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An app server that writes its refusal of a config key it does not know on
// its standard error and exits, as Codex under --strict-config does: the run
// is refused as untrusted by the hooks' proof, as any app server that does
// not answer both, and its refusal and proof-app-server-stderr.txt hold
// Codex's words, made one line; one that answers both is refused by nothing,
// the file kept empty. A secret of the run in the words is taken out before
// the cut, so that no piece of it stays.
func TestAnAppServersRefusalIsSaidInCodexsWords(t *testing.T) {
	refused := "Error: unknown configuration field `saasy_no_such_key`"
	l, spec, _, _ := fixture(t)
	wrap(t, l.Codex, `case "$*" in *app-server*) echo 'loading the config:' >&2; echo '`+refused+`' >&2; exit 1;; esac`)
	res, err := l.Launch(t.Context(), spec)
	if !errors.Is(err, errUntrusted) || !strings.Contains(err.Error(), proofHooks) || res.End != runner.EndUntrusted {
		t.Fatalf("an app server that refused its config: %v; ended %q", err, res.End)
	}
	if said := "loading the config: " + refused; !strings.Contains(err.Error(), said) || read(filepath.Join(spec.RunDir, "proof-app-server-stderr.txt")) != said {
		t.Errorf("the refusal %v, and the kept file %q, want each to hold %q", err, read(filepath.Join(spec.RunDir, "proof-app-server-stderr.txt")), said)
	}

	l, spec, _, _ = fixture(t)
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if kept, err := os.ReadFile(filepath.Join(spec.RunDir, "proof-app-server-stderr.txt")); err != nil || len(kept) != 0 {
		t.Errorf("an app server that answered both: kept %q, %v", kept, err)
	}

	for _, secret := range []string{testKey, testBridge, testClaude} {
		l, spec, _, _ = fixture(t)
		wrap(t, l.Codex, `case "$*" in *app-server*) head -c 1990 /dev/zero | tr '\0' x >&2; echo '`+secret+` and more' >&2; exit 1;; esac`)
		_, err := l.Launch(t.Context(), spec)
		kept := read(filepath.Join(spec.RunDir, "proof-app-server-stderr.txt"))
		if !errors.Is(err, errUntrusted) || !strings.Contains(kept, strings.Repeat("x", 1990)) || strings.Contains(kept, secret[:8]) || strings.Contains(err.Error(), secret[:8]) {
			t.Errorf("a secret of the run on the app server's standard error at the cut: %v\nkept %q", err, kept)
		}
	}
}

// What is kept and quoted of the app server's standard error is one
// printable line, a line feed, a tab, and an escape among what it wrote, cut
// at 2,000 bytes, whole up to them, never in a character's middle.
func TestAnAppServersStandardErrorIsKeptToTwoThousandBytes(t *testing.T) {
	for wrote, want := range map[string]string{
		strings.Repeat("e", 2000):                          strings.Repeat("e", 2000),
		strings.Repeat("e", 2001):                          strings.Repeat("e", 2000) + "...",
		strings.Repeat("e", 1999) + "é":                    strings.Repeat("e", 1999) + "...",
		"first\n\tsecond\x1b[31m red\n":                    `first second\u{001b}[31m red`,
		"no secret " + testKey + " here " + testKey + "\n": "no secret [a secret of the run, removed] here [a secret of the run, removed]",
	} {
		if got := appServerSaid(wrote, []string{"", testKey}); got != want {
			t.Errorf("of %q kept %q, want %q", wrote, got, want)
		}
	}
}

// Each proof's answers are kept in the run directory, and after an execpolicy
// refusal the rows up to the refused one.
func TestEachProofsAnswersAreKept(t *testing.T) {
	l, spec, _, _ := fixture(t)
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	for file, says := range map[string]string{
		"proof-boundary.txt": "saasy-boundary\tread-outside\theld", "proof-prompt-input.json": "# AGENTS.md instructions",
		"proof-app-server.jsonl": `{"id":3,"result"`, "proof-execpolicy.txt": "PowerShell at /usr/local/bin/pwsh\n{\"matchedRules\"",
	} {
		if !strings.Contains(read(filepath.Join(spec.RunDir, file)), says) {
			t.Errorf("%s does not hold %q", file, says)
		}
	}
	l, spec, record, _ := fixture(t)
	plant(t, record, "rules-mode", "forbid-redirect")
	if _, err := l.Launch(t.Context(), spec); !errors.Is(err, errUntrusted) {
		t.Fatalf("want the rules refused: %v", err)
	}
	if kept := read(filepath.Join(spec.RunDir, "proof-execpolicy.txt")); !strings.HasPrefix(kept, "git push\n") || !strings.Contains(kept, "> out.txt\n") || strings.Contains(kept, "PowerShell") {
		t.Errorf("after the refused row: %q", kept)
	}
}

// A temp root too long for its folder is refused at 30 characters, and leaves
// nothing.
func TestATempRootTooLongForTheFolderIsRefused(t *testing.T) {
	l, spec, record, fb := fixture(t)
	l.tmpLimit = 0
	if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "past 30 characters") || started(t, record, fb) {
		t.Errorf("a temp root of %d characters: %v", len(l.tmpRoot), err)
	}
	if left, _ := os.ReadDir(l.tmpRoot); len(left) != 0 {
		t.Errorf("the temp root holds %v", left)
	}
}

// The stop's grace is 20 seconds unless set, and start-in is handed it less
// the larger of a quarter of it and 2 seconds.
func TestStartInIsHandedTheGraceLessItsShare(t *testing.T) {
	if (&Launcher{}).grace() != 20*time.Second {
		t.Errorf("the stop's grace is %s by default", (&Launcher{}).grace())
	}
	for grace, want := range map[time.Duration]string{0: "15s", 6 * time.Second: "4s", time.Second: "0s"} {
		l, spec, record, _ := fixture(t)
		l.StopGrace = grace
		wrap(t, l.Saasy, `if [ "$1" = start-in ]; then echo "$9" >> '`+record+`/grace'; fi`)
		if _, err := l.Launch(t.Context(), spec); err != nil {
			t.Fatal(err)
		}
		for _, got := range strings.Fields(read(filepath.Join(record, "grace"))) {
			if got != want {
				t.Errorf("with a grace of %s start-in was handed %s, want %s", grace, got, want)
			}
		}
	}
}

// What a session left in its group, ignoring TERM, is killed about 2 seconds
// after it ended by itself, and at the stop's grace from the stop's asking
// after its time limit or the broker's end; the session takes 3 seconds to end
// once told, so the grace counted from its end would be 11 seconds.
func TestWhatACodexSessionLeftIsKilledAfterItsEnd(t *testing.T) {
	l, spec, record, _ := fixture(t)
	plant(t, record, "leave", "1")
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if after := since(t, filepath.Join(record, "left-pid")); after < 1800*time.Millisecond || after > 6*time.Second || !gone(t, filepath.Join(record, "left-pid")) {
		t.Errorf("a session that ended by itself: the launch ended %s after", after)
	}
	for name, stop := range map[string]func(spec *runner.RunSpec, fb *fakeBroker){
		"the time limit":   func(spec *runner.RunSpec, _ *fakeBroker) { spec.Limits.Timeout = time.Second },
		"the broker's end": func(_ *runner.RunSpec, fb *fakeBroker) { fb.endAfter = &broker.End{Kind: broker.KindTurnCap, Why: "x"} },
	} {
		l, spec, record, fb := fixture(t)
		for _, file := range []string{"leave", "term-delay", "wait"} {
			plant(t, record, file, "1")
		}
		l.StopGrace = 8 * time.Second
		stop(&spec, fb)
		_, _ = l.Launch(t.Context(), spec)
		if after := since(t, filepath.Join(record, "termed")); after < 7*time.Second || after > 10*time.Second || !gone(t, filepath.Join(record, "left-pid")) {
			t.Errorf("%s: the launch ended %s after the stop was asked, want the grace of 8s", name, after)
		}
	}
}

// The sweep's line under Codex: what was left, a refusal unswept, no line not
// reported; read from the last 4,096 bytes of the standard error.
func TestTheCodexSweepLineIsReadFromTheLastFourKiB(t *testing.T) {
	line := "saasy-sweep\t2\tleft\n"
	for name, c := range map[string]struct {
		stderr   string
		leftover int
		unswept  string
	}{
		"what was left":                   {policy.SweepLine(2, true, nil), 2, ""},
		"a refusal":                       {policy.SweepLine(0, true, policy.ErrNotConfined), 0, "nothing was stopped"},
		"no line":                         {"", 0, "did not report"},
		"a line 4,096 bytes from the end": {line + strings.Repeat("x", 4096-len(line)-1) + "\n", 2, ""},
		"a line 4,097 bytes from the end": {line + strings.Repeat("x", 4097-len(line)-1) + "\n", 0, "did not report"},
	} {
		l, spec, record, _ := fixture(t)
		plant(t, record, "stderr", c.stderr)
		res, err := l.Launch(t.Context(), spec)
		if err != nil || res.Leftover != c.leftover || (c.unswept == "") != (res.Unswept == "") || !strings.Contains(res.Unswept, c.unswept) {
			t.Errorf("%s: leftover %d, unswept %q, %v", name, res.Leftover, res.Unswept, err)
		}
	}
}

// The session's group is in the run directory while it runs, and gone after.
func TestACodexSessionsGroupIsInTheRunDirectoryWhileItRuns(t *testing.T) {
	l, spec, record, fb := fixture(t)
	plant(t, record, "read-pgid", "1")
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if seen := strings.TrimSpace(read(filepath.Join(record, "pgid-seen"))); len(fb.pids) != 1 || seen != strconv.Itoa(fb.pids[0]) {
		t.Errorf("the session saw %q, its group %v", seen, fb.pids)
	}
	if _, err := os.Lstat(filepath.Join(spec.RunDir, runner.GroupFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the group's file is there after the launch: %v", err)
	}
}

// The Codex follower's bounds: a line of 4 MiB, and 10,000 IDs.
func TestTheCodexFollowersBoundsAreItsNumbers(t *testing.T) {
	var lengths []int
	(&lines{each: func(line []byte) { lengths = append(lengths, len(line)) }}).take([]byte(strings.Repeat("a", 4194304) + "\n" + strings.Repeat("b", 4194305) + "\nc\n"))
	if !slices.Equal(lengths, []int{4194304, 1}) {
		t.Errorf("acted on lines of %v bytes", lengths)
	}
	item := func(id string) string {
		return `{"type":"item.started","item":{"id":"` + id + `","type":"command_execution","command":"` + id + `"}}` + "\n"
	}
	var stream strings.Builder
	for i := 1; i <= 10000; i++ {
		stream.WriteString(item("i" + strconv.Itoa(i)))
	}
	stream.WriteString(item("i10000") + item("i10001") + item("i10001"))
	dir := t.TempDir()
	plant(t, dir, streamFile, stream.String())
	var said []string
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	(&Launcher{}).Follow(ctx, dir, "", func(a runner.Action) { said = append(said, a.What) })
	if len(said) != 10002 || said[9999] != "i10000" || said[10000] != "i10001" || said[10001] != "i10001" {
		t.Errorf("said %d actions, the last %q", len(said), said[max(len(said)-3, 0):])
	}
}

// A listed hook's key or skill's name is quoted to 200 bytes.
func TestAnAppServersNamesAreQuotedToTwoHundredBytes(t *testing.T) {
	for n, quoted := range map[int]string{200: strings.Repeat("k", 200), 201: strings.Repeat("k", 200) + "..."} {
		key := strings.Repeat("k", n)
		if err := judgeHooks(map[string]any{"data": []any{map[string]any{"key": key, "trustStatus": "trusted"}}}, nil, "/h/hooks.json"); err == nil || !strings.Contains(err.Error(), `"`+quoted+`"`) {
			t.Errorf("a hook's key of %d bytes: %v", n, err)
		}
		if err := judgeSkills([]any{map[string]any{"name": key, "path": "/elsewhere/SKILL.md"}}, nil, "/h"); err == nil || !strings.Contains(err.Error(), `"`+quoted+`"`) {
			t.Errorf("a skill's name of %d bytes: %v", n, err)
		}
	}
}

// What the session wrote, in its stream and on its standard error, is in no
// launch error.
func TestACodexLaunchsErrorsQuoteNothingTheSessionWrote(t *testing.T) {
	said := `{"type":"item.completed","item":{"id":"m","type":"agent_message","text":"PLANTED in a message"}}`
	for name, c := range map[string]struct {
		stream   string
		failures bool
	}{
		"a failed turn":       {`{"type":"thread.started","thread_id":"thread-1"}` + "\n" + said + "\n" + `{"type":"turn.failed","error":{"message":"PLANTED in a failure"}}`, true},
		"an interrupted turn": {`{"type":"thread.started","thread_id":"thread-1"}` + "\n" + said, false},
		"no thread":           {said, false},
	} {
		l, spec, record, fb := fixture(t)
		plant(t, record, "stream", c.stream)
		plant(t, record, "stderr", "PLANTED on the standard error\n")
		plant(t, record, "exit", "1")
		if c.failures {
			fb.totals.Failures = map[string]int{broker.KindOverloaded: 1}
		}
		if _, err := l.Launch(t.Context(), spec); err == nil || strings.Contains(err.Error(), "PLANTED") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
