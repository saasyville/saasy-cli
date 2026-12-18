package codex

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/policy"
)

// Each of a proof call's standard output and standard error, prompt-input's
// and each of execpolicy's, is a regular file of the run directory, the two
// apart, and none is left there once the launch has ended.
func TestAProofCallsStreamsAreRegularFilesOfTheRunDirectory(t *testing.T) {
	l, spec, record, _ := fixture(t)
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	calls := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(read(filepath.Join(record, "codex-streams"))), "\n") {
		words := strings.Fields(line)
		call := ""
		for _, c := range []string{"prompt-input", "execpolicy"} {
			if strings.Contains(line, " "+c+" ") {
				call = c
			}
		}
		if call == "" {
			continue
		}
		calls[call]++
		if words[0] == "not-a-file" || words[0] == "elsewhere" || words[1] == "not-a-file" || words[1] == "elsewhere" || words[0] == words[1] {
			t.Errorf("a call's standard output and standard error are not two files of the run directory: %s", line)
			continue
		}
		for _, name := range words[:2] {
			if _, err := os.Lstat(filepath.Join(spec.RunDir, name)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s is left in the run directory: %v", name, err)
			}
		}
	}
	if calls["prompt-input"] != 1 || calls["execpolicy"] != 4 {
		t.Errorf("the calls seen: %v", calls)
	}
}

// A proof call that writes past 2 MiB to either stream is said to, its error
// naming the stream, the first MiB of what it wrote read all the same and no
// file of the call left: one that writes without end, itself or by a process
// it left behind, is stopped, its writer gone; one that ignores the stop's
// SIGUSR2 is killed 2 seconds after; and one that ended before a look found
// the bound passed is said to have ended. A prompt-input or execpolicy call
// so stopped is the launch's error and not untrusted, what was read kept: the
// first MiB of prompt-input's answer, and the answers of the execpolicy calls
// before the one stopped.
func TestAProofCallPastItsBoundOnDiskIsStoppedAndItsFirstMiBRead(t *testing.T) {
	// A call that is not stopped ends at this bound.
	shortened(t, &proofTimeout, 20*time.Second)
	l, _, _, _ := fixture(t)
	files := t.TempDir()
	b := boxed{runtime: policy.Runtime{File: l.Sandbox}, settings: "unused", saasy: l.Saasy, from: t.TempDir(),
		confined: policy.Confined{Outside: os.Getpid(), Closed: t.TempDir()},
		env:      []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + t.TempDir(), "CLAUDE_CODE_TMPDIR=" + t.TempDir()}, files: files}
	// call runs script and checks what it says and reads, returning how long
	// it took and the file its writer's process ID is in.
	call := func(name, script string, stderr bool, says string) (time.Duration, string) {
		pid := filepath.Join(t.TempDir(), "pid")
		began := time.Now()
		_, out, errOut, err := b.call(t.Context(), t.TempDir(), nil, "/bin/sh", "-c", strings.ReplaceAll(script, "{pid}", pid))
		took := time.Since(began)
		stream, wrote, other := "its standard output", out, errOut
		if stderr {
			stream, wrote, other = "its standard error", errOut, out
		}
		if err == nil || !strings.Contains(err.Error(), "past its bound on disk, 2 MiB a stream, to "+stream+", and "+says) {
			t.Errorf("%s: %v", name, err)
		}
		if len(wrote) != 1<<20 || strings.Trim(wrote, "x\n") != "" || other != "" {
			t.Errorf("%s: read %d bytes of %s and %q of the other", name, len(wrote), stream, other)
		}
		if left, _ := os.ReadDir(files); len(left) != 0 {
			t.Errorf("%s: the call left %v", name, left)
		}
		return took, pid
	}
	for name, c := range map[string]struct {
		script string
		stderr bool
	}{
		"to its standard output":      {"echo $$ > {pid}; exec yes x", false},
		"to its standard error":       {"echo $$ > {pid}; exec yes x >&2", true},
		"by a process it left behind": {"yes x & echo $! > {pid}; exit 0", false},
		"ignoring the stop's SIGUSR2": {"trap '' USR2; echo $$ > {pid}; exec yes x >&2", true},
	} {
		// Stopped at a look, before the sweep's own kill 2 seconds after the
		// call's end; one that ignores SIGUSR2 killed 2 seconds after.
		took, pid := call(name, c.script, c.stderr, "was stopped")
		ignores := strings.Contains(name, "SIGUSR2")
		if !gone(t, pid) || !ignores && took >= 2*time.Second || ignores && (took < 2*time.Second || took > 10*time.Second) {
			t.Errorf("%s: its writer is not gone, or was stopped %s after the start", name, took)
		}
	}
	// No look before the call ends: the bound is seen passed at the last.
	watch := callWatch
	callWatch = time.Hour
	for name, stderr := range map[string]bool{"4 MiB to its standard output, before a look": false, "4 MiB to its standard error, before a look": true} {
		call(name, "head -c 4194304 /dev/zero | tr '\\0' x"+map[bool]string{true: " >&2"}[stderr], stderr, "ended")
	}
	callWatch = watch
	for name, c := range map[string]struct {
		lines, stream, file string
		kept                func(string) bool
	}{
		"prompt-input": {`case "$*" in *prompt-input*) exec yes x;; esac`, "its standard output", "proof-prompt-input.json",
			func(kept string) bool { return kept == strings.Repeat("x\n", 1<<19) }},
		// The answer to git push before it, and its own standard error made
		// one line and cut, never kept raw.
		"a later execpolicy": {`case "$*" in *'-- git push') ;; *execpolicy*) exec yes x >&2;; esac`, "its standard error", "proof-execpolicy.txt",
			func(kept string) bool {
				return strings.HasPrefix(kept, "git push\n{") && strings.Contains(kept, "forbidden") && strings.Contains(kept, "on its standard error: x x x") && !strings.Contains(kept, "x\nx")
			}},
	} {
		l, spec, _, fb := fixture(t)
		wrap(t, l.Codex, c.lines)
		res, err := l.Launch(t.Context(), spec)
		if err == nil || errors.Is(err, errUntrusted) || res.End != "" || !strings.Contains(err.Error(), "to "+c.stream+", and was stopped") || len(fb.pids) != 0 {
			t.Errorf("%s past its bound on disk: %v; ended %q", name, err, res.End)
		}
		if kept := read(filepath.Join(spec.RunDir, c.file)); !c.kept(kept) {
			t.Errorf("%s past its bound on disk: %s holds %.200q", name, c.file, kept)
		}
	}
}

// A proof call that ends inside its time bound is said by how it ended,
// cleanly or by its exit status, though what it left in its group keeps the
// sweep going past the bound; one its caller stops is said so, apart from the
// bound.
func TestAProofCallIsSaidByHowItEndedThoughItsSweepRunsPastItsBound(t *testing.T) {
	shortened(t, &proofTimeout, time.Second)
	l, _, _, _ := fixture(t)
	b := boxed{runtime: policy.Runtime{File: l.Sandbox}, settings: "unused", saasy: l.Saasy, from: t.TempDir(),
		confined: policy.Confined{Outside: os.Getpid(), Closed: t.TempDir()},
		env:      []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + t.TempDir(), "CLAUDE_CODE_TMPDIR=" + t.TempDir()}, files: t.TempDir()}
	for _, status := range []int{0, 3} {
		began := time.Now()
		ended, _, _, err := b.call(t.Context(), t.TempDir(), nil, "/bin/sh", "-c", "sleep 30 >/dev/null 2>&1 & exit "+strconv.Itoa(status))
		if took := time.Since(began); took < 1500*time.Millisecond {
			t.Fatalf("the sweep ended %s after the start, inside the bound", took)
		}
		if err != nil || ended == nil || ended.ExitCode() != status {
			t.Errorf("a call that exited %d inside its bound: %v, %v", status, ended, err)
		}
	}
	ctx, stop := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, stop)
	if _, _, _, err := b.call(ctx, t.TempDir(), nil, "/bin/sh", "-c", "exec sleep 30"); err == nil || !strings.Contains(err.Error(), "was stopped before it finished: context canceled") {
		t.Errorf("a call its caller stopped: %v", err)
	}
}

// A prompt-input past its time bound has what it wrote kept as on a clean
// end, its answer and its standard error, and its error quotes the latter.
func TestAPromptInputPastItsTimeBoundHasItsWordsKeptAndQuoted(t *testing.T) {
	shortened(t, &proofTimeout, 3*time.Second)
	l, spec, _, _ := fixture(t)
	wrap(t, l.Codex, `case "$*" in *prompt-input*) printf '[{"type":' ; echo 'waiting on' >&2; echo 'the input' >&2; exec sleep 60;; esac`)
	res, err := l.Launch(t.Context(), spec)
	if err == nil || errors.Is(err, errUntrusted) || res.End != "" || !strings.Contains(err.Error(), `did not finish in 3s; on its standard error it wrote "waiting on the input"`) {
		t.Errorf("a prompt-input past its bound: %v; ended %q", err, res.End)
	}
	if out, said := read(filepath.Join(spec.RunDir, "proof-prompt-input.json")), read(filepath.Join(spec.RunDir, "proof-prompt-input-stderr.txt")); out != `[{"type":` || said != "waiting on the input" {
		t.Errorf("kept %q and %q", out, said)
	}
}

// A secret of the run on a call's standard error is taken out before any cut:
// one across the 1 MiB read after a long run of spaces, which the line made
// of it would bring within its first 2,000 bytes, and one broken over two
// lines. Neither is left, whole or in part, in the kept file or the error;
// nor is a piece of one that was cut before it was quoted, at the 2,000-byte
// cut.
func TestARunsSecretOnACallsStandardErrorIsTakenOutBeforeAnyCut(t *testing.T) {
	for name, lines := range map[string]string{
		"across the read": `head -c 1048564 /dev/zero | tr '\0' ' ' >&2; echo '` + testKey + ` and after' >&2; exit 1`,
		"over two lines":  `echo 'the key ` + testKey[:20] + `' >&2; echo '  ` + testKey[20:] + ` was refused' >&2; exit 1`,
	} {
		l, spec, _, _ := fixture(t)
		wrap(t, l.Codex, `case "$*" in *prompt-input*) `+lines+`;; esac`)
		_, err := l.Launch(t.Context(), spec)
		kept := read(filepath.Join(spec.RunDir, "proof-prompt-input-stderr.txt"))
		if err == nil || kept == "" || strings.Contains(kept, testKey[:4]) || strings.Contains(err.Error(), testKey[:4]) || strings.Contains(kept, testKey[20:24]) {
			t.Errorf("%s: kept %q; %v", name, kept, err)
		}
	}
	if said := appServerSaid(strings.Repeat("x", 1995)+"\n"+testKey[:20], []string{testKey}); said != strings.Repeat("x", 1995)+" ..." {
		t.Errorf("a piece of a secret at the 2,000-byte cut: %q", said[min(1990, len(said)):])
	}
}

// Where the fixture's runtime leaves its standard output and its standard
// error non-blocking, as the pinned one can, an answer of prompt-input's past
// 200 KiB, far more than a pipe holds, written by write(2) as Rust's println!
// writes it, a failed write a panic: the prompt proof passes, and
// proof-prompt-input.json is all that Codex wrote.
func TestALongPromptAnswerSurvivesNonBlockingStreams(t *testing.T) {
	l, spec, record, _ := fixture(t)
	wrap(t, l.Sandbox, "exec '"+os.Args[0]+"' nonblocking \"$0.orig\" \"$@\"")
	plant(t, record, "raw-long", "1")
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	wrote := read(filepath.Join(record, "prompt-wrote"))
	if read(filepath.Join(record, "stdout-nonblocking")) != "true" || len(wrote) < 200<<10 {
		t.Fatalf("the fake wrote %d bytes, its standard output non-blocking: %q", len(wrote), read(filepath.Join(record, "stdout-nonblocking")))
	}
	if kept := read(filepath.Join(spec.RunDir, "proof-prompt-input.json")); kept != wrote {
		t.Errorf("proof-prompt-input.json holds %d bytes, not the %d Codex wrote; its end: %q", len(kept), len(wrote), kept[max(len(kept)-300, 0):])
	}
}

// proof-prompt-input.json holds what prompt-input wrote on its standard
// output alone, and proof-prompt-input-stderr.txt what it wrote on its
// standard error, made one line; one that wrote nothing there leaves the
// file empty.
func TestPromptInputsAnswerIsKeptApartFromItsStandardError(t *testing.T) {
	l, spec, record, _ := fixture(t)
	wrap(t, l.Codex, `case "$*" in *prompt-input*) echo 'a warning of the input' >&2; echo 'on two lines' >&2;; esac`)
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if kept, wrote := read(filepath.Join(spec.RunDir, "proof-prompt-input.json")), read(filepath.Join(record, "prompt-wrote")); kept != wrote || wrote == "" {
		t.Errorf("proof-prompt-input.json holds %q, not what was written on the standard output, %q", kept, wrote)
	}
	if kept := read(filepath.Join(spec.RunDir, "proof-prompt-input-stderr.txt")); kept != "a warning of the input on two lines" {
		t.Errorf("proof-prompt-input-stderr.txt holds %q", kept)
	}
	l, spec, _, _ = fixture(t)
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if kept, err := os.ReadFile(filepath.Join(spec.RunDir, "proof-prompt-input-stderr.txt")); err != nil || len(kept) != 0 {
		t.Errorf("a prompt-input that wrote nothing on its standard error: kept %q, %v", kept, err)
	}
}

// A prompt-input call that ends other than with 0, Codex's panic on a failed
// write and its exit 101, a signal, the status start-in reports a signal by,
// or an exit with nothing said, is the launch's error and not untrusted,
// though what it wrote on its standard output is no answer: the error says
// how it ended, a status above 128 with the signal it stands for, and quotes
// what it wrote on its standard error, made one line, a secret of the run
// taken out, which proof-prompt-input-stderr.txt keeps.
func TestAPromptInputThatEndsOtherThanWithZeroIsTheLaunchsErrorInCodexsWords(t *testing.T) {
	panicked := "thread 'codex-main' (173868944) panicked at library/std/src/io/stdio.rs:1168:9:\n" +
		"failed printing to stdout: Resource temporarily unavailable (os error 35)\n" +
		"note: run with `RUST_BACKTRACE=1` environment variable to display a backtrace\n" + testKey + "\n"
	said := strings.Join(strings.Fields(strings.ReplaceAll(panicked, testKey, "[a secret of the run, removed]")), " ")
	for name, c := range map[string]struct{ lines, ended, said string }{
		"a panic":                       {`printf '[{"type":"message","content":[' ; cat '{panic}' >&2; exit 101`, "exit status 101", said},
		"a signal":                      {`echo 'stopped' >&2; kill -KILL $$`, "signal: killed", "stopped"},
		"a signal, as start-in says it": {`echo 'stopped' >&2; exit 137`, "exit status 137, as start-in reports a program signal 9 (killed) ended", "stopped"},
		"nothing said":                  {`exit 3`, "exit status 3", ""},
		"what it said alone":            {`echo 'the input could not be built' >&2; exit 1`, "exit status 1", "the input could not be built"},
	} {
		l, spec, _, fb := fixture(t)
		panicFile := filepath.Join(t.TempDir(), "panic")
		if err := os.WriteFile(panicFile, []byte(panicked), 0o600); err != nil {
			t.Fatal(err)
		}
		wrap(t, l.Codex, `case "$*" in *prompt-input*) `+strings.ReplaceAll(c.lines, "{panic}", panicFile)+`;; esac`)
		res, err := l.Launch(t.Context(), spec)
		if err == nil || errors.Is(err, errUntrusted) || res.End != "" || res.Failed || len(fb.pids) != 0 {
			t.Errorf("%s: %v; ended %q", name, err, res.End)
			continue
		}
		want := proofPrompt + " ended with " + c.ended + ", and wrote nothing on its standard error"
		if c.said != "" {
			want = proofPrompt + " ended with " + c.ended + "; on its standard error it wrote \"" + c.said + "\""
		}
		if !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), testKey[:8]) {
			t.Errorf("%s: %v\nwant it to hold %s", name, err, want)
		}
		if kept := read(filepath.Join(spec.RunDir, "proof-prompt-input-stderr.txt")); kept != c.said {
			t.Errorf("%s: proof-prompt-input-stderr.txt holds %q, want %q", name, kept, c.said)
		}
	}
}
