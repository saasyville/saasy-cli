package claudecode

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/runner"
)

// shortened sets a package variable for one test and puts it back after.
func shortened(t *testing.T, v *time.Duration, to time.Duration) {
	t.Helper()
	was := *v
	*v = to
	t.Cleanup(func() { *v = was })
}

// script writes an executable shell script and returns its path.
func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "script")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// leaves is a stand-in session's lines that leave a process in its group,
// ignoring the signals named, its ID in the file pid once it is going.
func leaves(pid, ignored string) string {
	return "sh -c 'trap \"\" " + ignored + "; echo $$ > " + pid + "; exec sleep 60' >/dev/null 2>&1 &\n" +
		"while [ ! -s " + pid + " ]; do sleep 0.01; done\n"
}

// gone reports whether the process whose ID the file pid holds has ended,
// given a moment to be reaped.
func gone(t *testing.T, pid string) bool {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimSpace(readFile(t, pid)))
	if err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(2 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if errors.Is(syscall.Kill(n, 0), syscall.ESRCH) {
			return true
		}
	}
	_ = syscall.Kill(n, syscall.SIGKILL)
	return false
}

// shell is a starter that runs a shell command in place of the vendor CLI.
func shell(t *testing.T, command string) starter {
	return starter{from: t.TempDir(), command: func(string, []string) (string, []string) {
		return "/bin/sh", []string{"-c", command}
	}}
}

// Where neither is pinned, the launch starts `claude` and `srt` as found on
// the PATH.
func TestAnUnpinnedCLIAndRuntimeAreFoundOnThePath(t *testing.T) {
	l, spec, record := fixture(t, stream(t), 0)
	t.Setenv("PATH", filepath.Dir(l.Binary)+":"+filepath.Dir(l.Sandbox)+":"+os.Getenv("PATH"))
	binary, err := filepath.EvalSymlinks(l.Binary)
	if err != nil {
		t.Fatal(err)
	}
	l.Binary, l.Sandbox = "", ""
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	for _, started := range strings.Fields(recorded(t, record, "started-as")) {
		if started != binary {
			t.Errorf("started %s, want the claude on the PATH, %s", started, binary)
		}
	}
	if strings.TrimSpace(recorded(t, record, "runtime-cwd")) == "" {
		t.Error("the srt on the PATH did not start")
	}
}

// With a pinned interpreter, a launch whose interpreter is missing or not a
// file, or whose runtime is a bare name, is refused and starts nothing, though
// the name is on the PATH: nothing is looked up.
func TestAPinnedRuntimeIsCheckedAndNeverLookedUp(t *testing.T) {
	node := script(t, "exec \"$@\"\n")
	for name, change := range map[string]func(l *Launcher){
		"a missing interpreter":   func(l *Launcher) { l.Node = filepath.Join(t.TempDir(), "node") },
		"an interpreter a folder": func(l *Launcher) { l.Node = t.TempDir() },
		"a runtime by a bare name": func(l *Launcher) {
			t.Setenv("PATH", filepath.Dir(l.Sandbox)+":"+os.Getenv("PATH"))
			l.Node, l.Sandbox = node, "srt"
		},
	} {
		l, spec, record := fixture(t, stream(t), 0)
		change(l)
		if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "is pinned") {
			t.Errorf("%s: %v", name, err)
		}
		for _, file := range []string{"runtime-cwd", "boundary-args", "started-as"} {
			if _, err := os.Stat(filepath.Join(record, file)); err == nil {
				t.Errorf("%s: something started (%s)", name, file)
			}
		}
	}
}

// Each call before the session stopped at its bound refuses the launch,
// saying it did not finish in the bound, 60 seconds unless a test shortens
// it; the stop is SIGUSR2 to the call's whole group, which a child of the
// group trapping it records.
func TestEachCallBeforeTheSessionIsStoppedAtItsBound(t *testing.T) {
	if preflightTimeout != 60*time.Second {
		t.Errorf("the calls' bound is %s, want 60s", preflightTimeout)
	}
	shortened(t, &preflightTimeout, 3*time.Second)
	for call, pattern := range map[string]string{
		"the boundary check":         `*"confine-check"*`,
		"the --init-only start":      `*"--init-only"*`,
		"doctor on the settings":     `*"/settings.json doctor"*`,
		"doctor on the control copy": `*"settings-control.json doctor"*`,
	} {
		l, spec, _ := fixture(t, stream(t), 0)
		trapped := filepath.Join(t.TempDir(), "usr2")
		l.Node = script(t, "case \"$*\" in "+pattern+") sh -c 'trap \": > "+trapped+"; exit 0\" USR2; while :; do sleep 0.05; done' & wait; exit 0;; esac\nexec \"$@\"\n")
		if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "did not finish in 3s") {
			t.Errorf("%s past its bound: %v", call, err)
		}
		if _, err := os.Stat(trapped); err != nil {
			t.Errorf("%s: no SIGUSR2 reached the child of its group: %v", call, err)
		}
	}
}

// A call that ignores SIGUSR2 is given 5 seconds, here shortened, to end, and
// is ended then.
func TestACallThatIgnoresItsStopIsEndedAfterItsWait(t *testing.T) {
	if callWait != 5*time.Second {
		t.Errorf("the wait after the stop is %s, want 5s", callWait)
	}
	shortened(t, &preflightTimeout, time.Second)
	shortened(t, &callWait, 2*time.Second)
	l, spec, _ := fixture(t, stream(t), 0)
	l.Node = script(t, "case \"$*\" in *confine-check*) trap '' USR2; exec sleep 30;; esac\nexec \"$@\"\n")
	began := time.Now()
	_, err := l.Launch(t.Context(), spec)
	if took := time.Since(began); err == nil || took < 3*time.Second || took > 8*time.Second {
		t.Errorf("after %s: %v; want the call ended once its bound and its wait had passed", took, err)
	}
}

// A process a call leaves in its group is killed 2 seconds after the call
// ends.
func TestAProcessACallLeavesIsKilledTwoSecondsAfter(t *testing.T) {
	pid := filepath.Join(t.TempDir(), "pid")
	began := time.Now()
	if _, _, err := vendorCall(t.Context(), shell(t, "sleep 30 >/dev/null 2>&1 & echo $! > "+pid), t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took < 1900*time.Millisecond || took > 6*time.Second || !gone(t, pid) {
		t.Errorf("the call returned after %s; want what it left killed about 2s after it ended", took)
	}
}

// A call keeps a MiB of what it prints, read from its pipe as the process
// writes it: the cap holds for what os/exec copies, not only for a direct
// write.
func TestACallKeepsAMiBOfWhatItPrintsThroughItsPipe(t *testing.T) {
	for printed, kept := range map[int]int{1048576: 1048576, 1048577: 1048576} {
		n := strconv.Itoa(printed)
		status, out, err := vendorCall(t.Context(), shell(t, "head -c "+n+" /dev/zero | tr '\\0' o"), t.TempDir(), nil)
		if err != nil || status != 0 || len(out) != kept || strings.Trim(out, "o") != "" {
			t.Errorf("%d bytes printed: %d kept, exited %d, %v", printed, len(out), status, err)
		}
	}
}

// The watch's defaults.
func TestTheWatchsBoundsAreItsNumbers(t *testing.T) {
	if initDeadline != 60*time.Second || loadedGrace != 20*time.Second || watchEvery != 100*time.Millisecond {
		t.Errorf("the first message's bound %s, the marker's %s, a look every %s", initDeadline, loadedGrace, watchEvery)
	}
}

// A stream line of 64 MiB with its newline is read, one a byte longer passed
// over, and the lines around it read.
func TestAStreamLineOfSixtyFourMiBIsRead(t *testing.T) {
	retry := `{"type":"system","subtype":"api_retry","session_id":"` + testRun + `"}` + "\n"
	for n, read := range map[int]bool{67108864: true, 67108865: false} {
		base := resultLine(`"subtype":"success","num_turns":7,"result":""`)
		long := resultLine(`"subtype":"success","num_turns":7,"result":"` + strings.Repeat("r", n-len(base)) + `"`)
		p, err := parseStream(strings.NewReader(initLine("Bash")+long+retry), testRun)
		if err != nil || p.hasResult != read || read && p.result.NumTurns != 7 || !p.hasInit || p.retries != 1 {
			t.Errorf("a line of %d bytes: result %v, init %v, retries %d, %v", n, p.hasResult, p.hasInit, p.retries, err)
		}
	}
}

// Of two first messages the first is kept, and of two results the last.
func TestTheFirstInitAndTheLastResultAreKept(t *testing.T) {
	second := strings.Replace(initLine("Read"), "claude-sonnet-5-5", "claude-opus-5-5", 1)
	p, err := parseStream(strings.NewReader(initLine("Bash")+second+
		resultLine(`"subtype":"error_max_turns","num_turns":3`)+resultLine(`"subtype":"success","num_turns":5`)), testRun)
	if err != nil || p.init.Model != "claude-sonnet-5-5" || strings.Join(p.init.Tools, ",") != "Bash" || p.result.Subtype != "success" || p.result.NumTurns != 5 {
		t.Errorf("kept the init %s %v and the result %s %d: %v", p.init.Model, p.init.Tools, p.result.Subtype, p.result.NumTurns, err)
	}
}

// A failed sign-in on any assistant line counts, whatever the later ones say.
func TestAFailedSignInOnAnyLineEndsTheLaunch(t *testing.T) {
	said := func(err string) string {
		return `{"type":"assistant","session_id":"` + testRun + `"` + err + `,"message":{}}` + "\n"
	}
	l, spec, _ := fixture(t, initLine("Bash")+said(`,"error":"authentication_failed"`)+said("")+said(`,"error":"overloaded_error"`)+
		resultLine(`"subtype":"success","is_error":true,"num_turns":1`), 1)
	if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "no usable login") {
		t.Errorf("want the launch ended as no usable login: %v", err)
	}
}

// What a session left in its group, ignoring TERM, is killed about 2 seconds
// after a session that ended by itself or was caught outside its rules, though
// the stop's grace is 30 seconds.
func TestWhatASessionLeftIsKilledTwoSecondsAfterItEnded(t *testing.T) {
	for name, body := range map[string]string{
		"ended by itself": "printf '%s' '" + initLine("Bash") + resultLine(`"subtype":"success","is_error":false,"num_turns":1`) + "'\n",
		"caught":          "printf '%s' '" + initLine("Bash", "RemoteTrigger") + "'\nwhile :; do sleep 0.05; done\n",
	} {
		l, spec, _ := fixture(t, "", 0)
		pid := filepath.Join(t.TempDir(), "pid")
		l.Binary, _ = vendorScript(t, "cat >/dev/null\n"+leaves(pid, "TERM USR2")+body)
		l.StopGrace = 30 * time.Second
		began := time.Now()
		_, _ = l.Launch(t.Context(), spec)
		if took := time.Since(began); took < 2*time.Second || took > 10*time.Second || !gone(t, pid) {
			t.Errorf("%s: the launch took %s; want what was left killed about 2s after", name, took)
		}
	}
}

// After a stop at the time limit, what was left is killed at the stop's
// grace from the stop's asking, not from the end of the wait for the session,
// which here takes 3 seconds to end once told.
func TestWhatAStoppedSessionLeftIsKilledAtTheGraceFromTheAsking(t *testing.T) {
	l, spec, _ := fixture(t, "", 0)
	dir := t.TempDir()
	pid, termed := filepath.Join(dir, "pid"), filepath.Join(dir, "termed")
	l.Binary, _ = vendorScript(t, "cat >/dev/null\n"+leaves(pid, "TERM")+"trap ': > "+termed+"; sleep 3; exit 0' TERM\n"+
		"printf '%s' '"+initLine("Bash")+"'\nwhile :; do sleep 0.05; done\n")
	l.StopGrace, spec.Limits.Timeout = 8*time.Second, time.Second
	if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "time limit") {
		t.Fatalf("want the time limit: %v", err)
	}
	ended := time.Now()
	info, err := os.Stat(termed)
	if err != nil {
		t.Fatal(err)
	}
	// From the wait's end it would be 11 seconds, or 5 at the 2 seconds of a
	// session that ended by itself.
	if after := ended.Sub(info.ModTime()); after < 7*time.Second || after > 10*time.Second || !gone(t, pid) {
		t.Errorf("the launch ended %s after the stop was asked; want the grace of 8s", after)
	}
}

// The sweep's line is read from the last 4,096 bytes of the standard error.
func TestTheSweepLineIsReadFromTheLastFourKiB(t *testing.T) {
	line := "saasy-sweep\t2\tleft\n"
	for from, read := range map[int]bool{4096: true, 4097: false} {
		l, spec, record := fixture(t, stream(t), 0)
		if err := os.WriteFile(filepath.Join(record, "sweep-says"), []byte(line+strings.Repeat("x", from-len(line)-1)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := l.Launch(t.Context(), spec)
		if err != nil || (res.Leftover == 2) != read || !read && !strings.Contains(res.Unswept, "did not report") {
			t.Errorf("a line %d bytes from the end: leftover %d, unswept %q, %v", from, res.Leftover, res.Unswept, err)
		}
	}
}

// A link at the process group's file is not written through: its target is
// unchanged, the launch goes on, and the link is gone after.
func TestALinkAtTheGroupFileIsNotWrittenThrough(t *testing.T) {
	l, spec, _ := fixture(t, stream(t), 0)
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	group := filepath.Join(spec.RunDir, runner.GroupFile)
	if err := os.MkdirAll(spec.RunDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, group); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if got := readFile(t, target); got != "mine\n" {
		t.Errorf("the link's target holds %q", got)
	}
	if _, err := os.Lstat(group); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the group's file is there after the launch: %v", err)
	}
}

// The follower's bounds: a line of 4 MiB, a look of 8 MiB, an ID of 128 bytes,
// and 10,000 IDs.
func TestTheFollowersBoundsAreItsNumbers(t *testing.T) {
	var got []string
	path := filepath.Join(t.TempDir(), streamFile)
	f := &follower{path: path, session: followSession, seen: map[string]bool{}, emit: func(a runner.Action) { got = append(got, a.What) }}
	sized := func(id, what string, n int) string {
		base := toolUse(followSession, id, "Bash", `{"command":"`+what+`","pad":""}`)
		return toolUse(followSession, id, "Bash", `{"command":"`+what+`","pad":"`+strings.Repeat("p", n-len(base)+1)+`"}`)
	}
	look := func(text string, want ...string) {
		t.Helper()
		got = nil
		file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = file.WriteString(text)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		if f.read(); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("reported %q, want %q", got, want)
		}
	}
	look(sized("l1", "at", 4194304), "at")
	look(sized("l2", "past", 4194305))
	look(toolUse(followSession, "l3", "Bash", `{"command":"after"}`), "after")
	long, longer := strings.Repeat("i", 128), strings.Repeat("j", 129)
	look(toolUse(followSession, long, "Bash", `{"command":"kept"}`)+toolUse(followSession, long, "Bash", `{"command":"kept"}`), "kept")
	look(toolUse(followSession, longer, "Bash", `{"command":"not"}`)+toolUse(followSession, longer, "Bash", `{"command":"not"}`), "not", "not")
	if !f.seen[long] || f.seen[longer] {
		t.Errorf("an ID of 128 bytes kept %v, of 129 %v", f.seen[long], f.seen[longer])
	}
	f.seen = map[string]bool{}
	for i := range 9999 {
		f.seen[strconv.Itoa(i)] = true
	}
	twice := func(id string) string {
		return toolUse(followSession, id, "Bash", `{"command":"`+id+`"}`) + toolUse(followSession, id, "Bash", `{"command":"`+id+`"}`)
	}
	look(twice("the10000th"), "the10000th")
	look(twice("the10001st"), "the10001st", "the10001st")
	if len(f.seen) != 10000 {
		t.Errorf("%d IDs kept", len(f.seen))
	}

	for size, want := range map[int]string{8388608: "early,late", 8388609: "late"} {
		got = nil
		early, late := toolUse(followSession, "e1", "Bash", `{"command":"early"}`), toolUse(followSession, "e2", "Bash", `{"command":"late"}`)
		filler := `{"type":"user","pad":"` + strings.Repeat("f", size-len(early)-len(late)-len(`{"type":"user","pad":""}`)-1) + `"}` + "\n"
		backlog := &follower{path: filepath.Join(t.TempDir(), streamFile), session: followSession, seen: map[string]bool{}, emit: f.emit}
		if err := os.WriteFile(backlog.path, []byte(early+filler+late), 0o600); err != nil {
			t.Fatal(err)
		}
		if backlog.read(); strings.Join(got, ",") != want || backlog.offset != int64(size) {
			t.Errorf("a backlog of %d bytes: reported %q, at %d", size, got, backlog.offset)
		}
	}
}

// A doctor that exits 1 is quoted to its first 2,000 bytes.
func TestADoctorsOutputIsQuotedToTwoThousandBytes(t *testing.T) {
	for printed, want := range map[int]string{2000: strings.Repeat("x", 2000), 2001: strings.Repeat("x", 2000) + "..."} {
		_, err := doctorFindings(t.Context(), shell(t, "head -c "+strconv.Itoa(printed)+" /dev/zero | tr '\\0' x; exit 1"), t.TempDir(), nil, "/settings.json")
		if err == nil || !strings.HasSuffix(err.Error(), "exited 1: "+want) {
			t.Errorf("a doctor that printed %d bytes: %.80v", printed, err)
		}
	}
}
