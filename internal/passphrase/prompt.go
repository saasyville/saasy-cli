// Package passphrase asks for the credentials folder's passphrase at the
// terminal: from /dev/tty, opened read-write, with echo off, type-ahead
// dropped, and the terminal's settings restored, dropping what was typed and
// not read, after the answer and on every signal that can stop the prompt, by
// golang.org/x/sys alone, since golang.org/x/term is not in the module and
// its ReadPassword leaves echo off when Ctrl-C ends the process. It is apart
// from credentials, which never asks: a command asks here, opens the key with
// what it was told (Unlock), and hands the key to the folder.
package passphrase

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/credentials"
)

// ErrNoTerminal is a prompt with no terminal to ask at.
var ErrNoTerminal = errors.New("there is no terminal to ask the passphrase at (/dev/tty cannot be opened)")

// openTTY opens the terminal a prompt asks at, getTermios and setTermios
// read and set its settings, and foreground says whether the process's group
// is the terminal's foreground group; a test's pseudo-terminal stands in for
// the first, and where none can be opened, as in a session, a stand-in
// terminal for all four. suspend stops the process where a suspend's own
// default would, and coreDumpsOff turns core dumps off before anything is
// asked; a test stands in for both.
var (
	openTTY    = func() (*os.File, error) { return os.OpenFile("/dev/tty", os.O_RDWR, 0) }
	getTermios = func(fd int) (*unix.Termios, error) { return unix.IoctlGetTermios(fd, getAttr) }
	setTermios = func(fd int, req uint, t *unix.Termios) error { return unix.IoctlSetTermios(fd, req, t) }
	foreground = func(fd int) (bool, error) {
		group, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
		if errors.Is(err, unix.ENOTTY) {
			// Not the process's controlling terminal: no job control stops it.
			return true, nil
		}
		return err == nil && group == unix.Getpgrp(), err
	}
	// A suspend's default stops the process, but in an orphaned group (serve
	// as a tmux pane's own command), where the system drops the signal, since
	// nothing could continue it. Once the prompt has caught the signal, Go
	// keeps its handler after signal.Stop and drops the signal raised again
	// (repo gotchas), so the stop is SIGSTOP, made only in a group a shell
	// continues: the parent in the process's session and of another group, as
	// a shell's job's is. In any other the prompt goes on asking.
	suspend = func(syscall.Signal) {
		parent := os.Getppid()
		group, gerr := unix.Getpgid(parent)
		session, serr := unix.Getsid(parent)
		own, oerr := unix.Getsid(0)
		if gerr == nil && serr == nil && oerr == nil && session == own && group != unix.Getpgrp() {
			_ = syscall.Kill(os.Getpid(), syscall.SIGSTOP)
		}
	}
	coreDumpsOff = credentials.NoCoreDumps
)

// Terminal reports whether there is a terminal to ask at.
func Terminal() bool {
	tty, err := openTTY()
	if err != nil {
		return false
	}
	tty.Close()
	return true
}

// stopping are the signals that can stop a prompt, each of which restores
// the terminal before it is acted on. The last three suspend the process.
var stopping = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGTSTP, syscall.SIGTTIN, syscall.SIGTTOU}

// maxAnswer bounds an answer, in bytes; a terminal's line is shorter.
const maxAnswer = 4 << 10

// Ask writes prompt to the terminal and reads one answer to its line's end,
// with echo off, core dumps turned off first: an empty one is refused. The
// caller clears it once the key is opened or sealed.
func Ask(prompt string) ([]byte, error) {
	if err := coreDumpsOff(); err != nil {
		return nil, err
	}
	tty, err := openTTY()
	if err != nil {
		return nil, ErrNoTerminal
	}
	defer tty.Close()
	answer, err := read(tty, prompt)
	if err == nil && len(answer) == 0 {
		err = errors.New("no passphrase was typed")
	}
	if err != nil {
		clear(answer)
		return nil, err
	}
	return answer, nil
}

// AskNew asks for a new passphrase, twice: refused when it is under
// credentials.MinPassphrase characters or the two answers differ, with no
// other rule.
func AskNew(what string) ([]byte, error) {
	first, err := Ask(what + " (at least fifteen characters): ")
	if err != nil {
		return nil, err
	}
	if n := utf8.RuneCount(first); n < credentials.MinPassphrase {
		clear(first)
		return nil, fmt.Errorf("the passphrase is %d characters, and it is at least %d", n, credentials.MinPassphrase)
	}
	again, err := Ask("The same again: ")
	if err != nil {
		clear(first)
		return nil, err
	}
	defer clear(again)
	if string(first) != string(again) {
		clear(first)
		return nil, errors.New("the two answers differ: nothing was changed")
	}
	return first, nil
}

// Tries is how many wrong answers a start takes before it ends.
const Tries = 3

// Opener is how a start on this terminal opens the folder's key: Unlock,
// Tries times; nil where there is no terminal to ask at.
func Opener() func(credentials.Folder) (*credentials.Key, error) {
	if !Terminal() {
		return nil
	}
	return func(f credentials.Folder) (*credentials.Key, error) { return Unlock(f, Tries) }
}

// Unlock asks for the folder's passphrase and opens its key with it
// (credentials.Folder.OpenKey), up to tries times while the answer is wrong,
// each answer cleared once it is tried.
func Unlock(f credentials.Folder, tries int) (*credentials.Key, error) {
	for try := 1; ; try++ {
		pass, err := Ask(fmt.Sprintf("Passphrase of the credentials folder %s: ", cli.WrittenOut(f.Dir)))
		if err != nil {
			return nil, err
		}
		key, err := f.OpenKey(pass)
		clear(pass)
		if err == nil || !errors.Is(err, credentials.ErrWrongPassphrase) {
			return key, err
		}
		if try == tries {
			return nil, fmt.Errorf("%w, %d times", err, tries)
		}
		if tty, terr := openTTY(); terr == nil {
			fmt.Fprintln(tty, "The passphrase is wrong; again.")
			tty.Close()
		}
	}
}

// read is Ask on tty, by asks (askOnce), each asking afresh: a signal of
// stopping while it asks is acted on as it would have been once the
// terminal is put back, a suspend stopping the process where its own default
// would (suspend) and the prompt asking again once it is continued, any other
// ending the prompt and raised again for whatever was waiting for it (main's,
// for an interrupt). A restore that fails ends the prompt, saying how echo
// comes back.
func read(tty *os.File, prompt string) ([]byte, error) {
	conn, err := tty.SyscallConn()
	fd := -1
	if err == nil {
		err = conn.Control(func(d uintptr) { fd = int(d) })
	}
	if err != nil {
		return nil, ErrNoTerminal
	}
	was, err := getTermios(fd)
	if err != nil {
		return nil, ErrNoTerminal
	}
	for {
		line, sig, err := askOnce(tty, fd, prompt, was)
		if sig == nil {
			return line, err
		}
		s, _ := sig.(syscall.Signal)
		if !suspends(s) {
			_ = syscall.Kill(os.Getpid(), s)
		}
		if !suspends(s) || err != nil {
			return nil, errors.Join(fmt.Errorf("the passphrase was not read: %v stopped the prompt", sig), err)
		}
		suspend(s)
	}
}

// suspends says whether s is one of stopping's that suspend the process.
func suspends(s syscall.Signal) bool {
	return s == syscall.SIGTSTP || s == syscall.SIGTTIN || s == syscall.SIGTTOU
}

// errWoken is a read the prompt ended (readLine's wake).
var errWoken = errors.New("the read was ended")

// askOnce asks once at tty, fd its descriptor and was its settings: refused
// where the process is not in the terminal's foreground, since a background
// job's settings call would stop it; then with the signals of stopping
// caught, the settings set with echo off (ECHO and ECHONL) and lines and
// signals on (ICANON, ISIG, and ICRNL, a return read as a line's end) by the
// call that drops type-ahead (setFlush), and the prompt written. It returns
// the answer to its line's end, or the signal caught first, the read then
// ended and what it had read cleared; either way the settings are put back
// as they were by setFlush again, which drops what was typed and not read,
// before the signals are let go.
func askOnce(tty *os.File, fd int, prompt string, was *unix.Termios) ([]byte, os.Signal, error) {
	if fg, err := foreground(fd); err != nil || !fg {
		return nil, nil, errors.Join(errors.New("saasy is not in its terminal's foreground, where it asks for the passphrase: bring it to the foreground (fg) and run it again"), err)
	}
	signals := make(chan os.Signal, 1)
	var caught []os.Signal
	for _, sig := range stopping {
		if !signal.Ignored(sig) {
			caught = append(caught, sig)
		}
	}
	// Notify with no signal named would relay every one.
	if len(caught) > 0 {
		signal.Notify(signals, caught...)
	}
	restore := func() error {
		err := setTermios(fd, setFlush, was)
		signal.Stop(signals)
		if err != nil {
			return fmt.Errorf("the terminal's settings could not be put back (%v): its echo may be off, and `stty sane` puts it back", err)
		}
		return nil
	}
	quiet := *was
	quiet.Lflag &^= unix.ECHO | unix.ECHONL
	quiet.Lflag |= unix.ICANON | unix.ISIG
	quiet.Iflag |= unix.ICRNL
	wake := make([]int, 2)
	err := setTermios(fd, setFlush, &quiet)
	if err == nil {
		_, err = io.WriteString(tty, prompt)
	}
	if err == nil {
		err = unix.Pipe(wake)
	}
	if err != nil {
		return nil, nil, errors.Join(err, restore())
	}
	defer unix.Close(wake[0])
	defer unix.Close(wake[1])
	unix.CloseOnExec(wake[0])
	unix.CloseOnExec(wake[1])
	type answer struct {
		line []byte
		err  error
	}
	done := make(chan answer, 1)
	go func() {
		line, err := readLine(fd, wake[0])
		done <- answer{line, err}
	}()
	select {
	case a := <-done:
		err := restore()
		// A signal caught after the answer and before the stop is acted on.
		select {
		case sig := <-signals:
			if s := sig.(syscall.Signal); suspends(s) {
				suspend(s)
			} else {
				_ = syscall.Kill(os.Getpid(), s)
			}
		default:
		}
		_, _ = io.WriteString(tty, "\n")
		if err != nil {
			clear(a.line)
			return nil, nil, err
		}
		return a.line, nil, a.err
	case sig := <-signals:
		_, _ = unix.Write(wake[1], []byte{0})
		clear((<-done).line)
		return nil, sig, restore()
	}
}

// readLine reads from the terminal fd to the end of a line, at most
// maxAnswer bytes, and returns the line without its line break; a byte on
// wake ends it, errWoken. It waits on both by select, since closing the file
// does not wake a read of macOS's /dev/tty, which kqueue, and so Go's poller,
// refuses (repo gotchas), so that the prompt ends its read itself. A buffer
// it does not return is cleared.
func readLine(fd, wake int) ([]byte, error) {
	buf := make([]byte, maxAnswer+1)
	fail := func(err error) ([]byte, error) { clear(buf); return nil, err }
	var in unix.FdSet
	if top := len(in.Bits) * unix.NFDBITS; fd >= top || wake >= top {
		return fail(fmt.Errorf("the terminal's descriptor is past the %d select can wait on", top))
	}
	for n := 0; n < len(buf); {
		in.Zero()
		in.Set(fd)
		in.Set(wake)
		if _, err := unix.Select(max(fd, wake)+1, &in, nil, nil, nil); err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return fail(err)
		}
		if in.IsSet(wake) {
			return fail(errWoken)
		}
		if !in.IsSet(fd) {
			continue
		}
		m, err := unix.Read(fd, buf[n:])
		switch {
		case errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN):
			continue
		case err != nil:
			return fail(err)
		case m == 0:
			return buf[:n], nil
		}
		if i := bytes.IndexByte(buf[n:n+m], '\n'); i >= 0 {
			clear(buf[n+i:])
			return bytes.TrimSuffix(buf[:n+i], []byte("\r")), nil
		}
		n += m
	}
	return fail(fmt.Errorf("the answer is longer than %d bytes", maxAnswer))
}
