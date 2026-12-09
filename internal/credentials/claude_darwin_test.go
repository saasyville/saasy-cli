package credentials

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/saasyville/saasy-cli/internal/config"
	"golang.org/x/sys/unix"
)

// foregroundChild makes the test binary the person's saasy of the sign-in's
// pseudo-terminal row, its value the folder the stand-ins record in.
const foregroundChild = "SAASY_TEST_SIGN_IN_FOREGROUND"

// On a person's terminal the sign-in runs in its foreground: a stand-in CLI
// that sets the terminal's mode and reads the pasted code, as Claude Code's
// sign-in does at "Paste code here if prompted >", ends within a bound with
// the line read, which a background group would be stopped at, and saasy's
// group holds the foreground again after it. saasy is the test binary,
// started as a shell starts a command, the leader of a session of its own on
// a pseudo-terminal; the row skips where none can be opened, as in a session.
func TestTheSignInRunsInTheTerminalsForeground(t *testing.T) {
	if record := os.Getenv(foregroundChild); record != "" {
		b := standInClaude(t, record, "stty -echo\nprintf 'Paste code here if prompted > '\nread code\nstty echo\necho \"$code\" > '"+filepath.Join(record, "code")+"'\n")
		b.Stdin, b.Stdout, b.Stderr = os.Stdin, os.Stdout, os.Stderr
		err := b.SignIn(t.Context(), t.TempDir())
		group, gerr := unix.IoctlGetInt(0, unix.TIOCGPGRP)
		if err != nil || gerr != nil || group != syscall.Getpgrp() {
			fmt.Fprintf(os.Stderr, "\nsigned in: %v; the foreground's group %d (%v), saasy's %d\n", err, group, gerr, syscall.Getpgrp())
			os.Exit(1)
		}
		os.Exit(0)
	}
	master, tty := openPTY(t)
	term, err := os.OpenFile(tty, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("the pseudo-terminal %s cannot be opened here: %v", tty, err)
	}
	defer term.Close()
	record := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestTheSignInRunsInTheTerminalsForeground$")
	cmd.Env = append(os.Environ(), foregroundChild+"="+record)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = term, term, term
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	shown := echoed(master)
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	deadline := time.After(30 * time.Second)
	for asked := false; ; {
		select {
		case err := <-ended:
			code, _ := os.ReadFile(filepath.Join(record, "code"))
			if err != nil || strings.TrimSpace(string(code)) != "the-pasted-code" {
				t.Errorf("the sign-in ended (%v) with %q read:\n%s", err, code, shown())
			}
			return
		case <-deadline:
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			t.Fatalf("the sign-in did not end within 30 seconds, stopped at the terminal:\n%s", shown())
		case <-time.After(20 * time.Millisecond):
			if !asked && strings.Contains(shown(), "Paste code here if prompted > ") {
				asked = true
				if _, err := master.Write([]byte("the-pasted-code\n")); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

// The sign-out runs in a session of its own, with no terminal, so the
// terminal's job control cannot stop it: on a pseudo-terminal with tostop
// set, a stand-in CLI whose sign-out writes a line there, and one that sets
// the terminal's modes on the descriptor it was given as output, each end
// signed out, and the sign-in follows in the terminal's foreground; a Ctrl-C
// typed on the terminal during the sign-out reaches saasy alone, whose stop
// ends it and the command with no sign-in. saasy is the test binary
// (signOutStopped), the leader of a session of its own on the
// pseudo-terminal; the rows skip where none can be opened, as in a session.
func TestTheSignOutRunsWithNoTerminal(t *testing.T) {
	if dir := os.Getenv(stoppingChild); dir != "" {
		signOutStopped(dir)
	}
	for _, row := range []struct {
		name, out string
		stop      bool
	}{
		{"a sign-out that writes a line", `echo 'Successfully logged out.'`, false},
		{"a sign-out that sets the terminal's modes on its output", `stty -echo <&1 && stty echo <&1`, false},
		{"a Ctrl-C during the sign-out", `echo 'Logging out' && stty -echo <&1 && stty echo <&1 && : > "$R/out" && exec sleep 30`, true},
	} {
		master, tty := openPTY(t)
		term, err := os.OpenFile(tty, os.O_RDWR|syscall.O_NOCTTY, 0)
		if err != nil {
			t.Skipf("the pseudo-terminal %s cannot be opened here: %v", tty, err)
		}
		defer term.Close()
		mode, err := unix.IoctlGetTermios(int(term.Fd()), unix.TIOCGETA)
		if err == nil {
			mode.Lflag |= unix.TOSTOP | unix.ISIG
			err = unix.IoctlSetTermios(int(term.Fd()), unix.TIOCSETA, mode)
		}
		dir, derr := filepath.EvalSymlinks(t.TempDir())
		if err = errors.Join(err, derr); err != nil {
			t.Fatal(err)
		}
		paths := config.Paths{Root: filepath.Join(dir, "root")}
		record, folder := filepath.Join(dir, "record"), paths.Login("plan")
		cli := "#!/bin/sh\nR='" + record + "'\necho \"$2\" >> \"$R/did\"\nif [ \"$2\" = logout ]; then\nrm \"$CLAUDE_CONFIG_DIR/.credentials.json\"\n" + row.out +
			" && echo ended >> \"$R/did\"\nelse\n: > \"$CLAUDE_CONFIG_DIR/.credentials.json\"\nfi\n"
		for _, sub := range []string{record, filepath.Join(dir, "tmp"), filepath.Join(dir, "cli"), folder} {
			if err := os.MkdirAll(sub, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		for path, body := range map[string]string{filepath.Join(dir, "runtime"): "shift 3\nexec \"$@\"\n", filepath.Join(dir, "cli", "claude"): cli, filepath.Join(folder, ".credentials.json"): ""} {
			if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestTheSignOutRunsWithNoTerminal$")
		cmd.Env = append(os.Environ(), stoppingChild+"="+dir)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = term, term, term
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		shown := echoed(master)
		ended := make(chan error, 1)
		go func() { ended <- cmd.Wait() }()
		deadline := time.After(20 * time.Second)
	wait:
		for typed := false; ; {
			select {
			case err = <-ended:
				break wait
			case <-deadline:
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				t.Fatalf("%s: the command did not end within 20 seconds, stopped at the terminal:\n%s", row.name, shown())
			case <-time.After(20 * time.Millisecond):
				if _, serr := os.Lstat(filepath.Join(record, "out")); row.stop && !typed && serr == nil {
					typed = true
					if _, err := master.Write([]byte{3}); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		did, _ := os.ReadFile(filepath.Join(record, "did"))
		want, says := "logout\nended\nlogin\n", "<nil>"
		if row.stop {
			want, says = "logout\n", "sign-out of the folder "+folder+" was stopped ("
		}
		// What saasy printed last may not yet have been read off the terminal.
		for end := time.Now().Add(5 * time.Second); !strings.Contains(shown(), says) && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
		}
		if err != nil || string(did) != want || !strings.Contains(shown(), says) {
			t.Errorf("%s: the command ended (%v), the CLI did %q:\n%s", row.name, err, did, shown())
		}
	}
}

// echoed reads what the pseudo-terminal's master end is given until it is
// closed, and is what was read so far.
func echoed(master *os.File) func() string {
	var mu sync.Mutex
	var said bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			mu.Lock()
			said.Write(buf[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return func() string { mu.Lock(); defer mu.Unlock(); return said.String() }
}

// openPTY is a new pseudo-terminal's two ends, by /dev/ptmx: grant, unlock,
// and the name of its terminal end (TIOCPTYGNAME, 128 bytes). It skips where
// the machine gives none.
func openPTY(t *testing.T) (master *os.File, tty string) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal can be opened here: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	conn, err := m.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var name [128]byte
	var ierr error
	if err := conn.Control(func(fd uintptr) {
		if ierr = unix.IoctlSetInt(int(fd), unix.TIOCPTYGRANT, 0); ierr != nil {
			return
		}
		if ierr = unix.IoctlSetInt(int(fd), unix.TIOCPTYUNLK, 0); ierr != nil {
			return
		}
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&name[0]))); errno != 0 {
			ierr = errno
		}
	}); err != nil || ierr != nil {
		t.Skipf("the pseudo-terminal's other end cannot be named here: %v %v", err, ierr)
	}
	return m, string(name[:bytes.IndexByte(name[:], 0)])
}
