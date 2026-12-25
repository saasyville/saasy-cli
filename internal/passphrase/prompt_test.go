package passphrase

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/saasyville/saasy-cli/internal/credentials"
)

// terminal is a terminal the prompt asks at (openTTY): master its other
// end, where a test types and the prompt's words arrive, and its settings;
// end is the end the prompt reads, a pseudo-terminal's opened by the test
// (held), or the stand-in's socket.
type terminal struct {
	master   *os.File
	held     *os.File
	end      int
	settings func(t *testing.T) unix.Termios
	// On the stand-in alone, under smu: sets are the requests its settings
	// were set by; pending is what was typed and not yet released by a line's
	// end or Ctrl-D, which a setFlush drops, as the kernel's does; refuse
	// fails a restore. background plays a prompt from a background job.
	smu        sync.Mutex
	sets       []uint
	pending    []byte
	refuse     error
	background atomic.Bool
	mu         sync.Mutex
	out        bytes.Buffer
}

// listen keeps what arrives at the terminal's other end.
func (term *terminal) listen() {
	buf := make([]byte, 1024)
	for {
		n, err := term.master.Read(buf)
		term.mu.Lock()
		term.out.Write(buf[:n])
		term.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// newPTY opens a real pseudo-terminal. This row skips in a Builder's
// session because the sandbox denies access to /dev/ptmx.
func newPTY(t *testing.T) *terminal {
	master, name := openPTY(t)
	held, err := os.OpenFile(name, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("the pseudo-terminal's end %s cannot be opened here: %v", name, err)
	}
	t.Cleanup(func() { held.Close() })
	conn, err := held.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	term := &terminal{master: master, held: held, settings: func(t *testing.T) unix.Termios {
		t.Helper()
		var got *unix.Termios
		var gerr error
		err := conn.Control(func(fd uintptr) { got, gerr = unix.IoctlGetTermios(int(fd), getAttr) })
		if err != nil || gerr != nil {
			t.Fatalf("the terminal's settings: %v %v", err, gerr)
		}
		return *got
	}}
	_ = conn.Control(func(fd uintptr) { term.end = int(fd) })
	go term.listen()
	was := openTTY
	openTTY = func() (*os.File, error) { return os.OpenFile(name, os.O_RDWR|syscall.O_NOCTTY, 0) }
	t.Cleanup(func() { openTTY = was })
	return term
}

// newStandIn plays a terminal on a socket pair: its settings kept here, a
// line held back until a line's end or Ctrl-D releases it, a set by
// setFlush dropping what was typed and not yet read, as the kernel's does,
// and each set's request kept.
func newStandIn(t *testing.T) *terminal {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range fds {
		if err := unix.SetNonblock(fd, true); err != nil {
			t.Fatal(err)
		}
	}
	term := &terminal{master: os.NewFile(uintptr(fds[1]), "master"), end: fds[0]}
	now := unix.Termios{Iflag: unix.ICRNL | unix.IXON, Oflag: unix.OPOST | unix.ONLCR, Lflag: unix.ECHO | unix.ECHOE | unix.ECHOK | unix.ICANON | unix.ISIG | unix.IEXTEN}
	term.settings = func(*testing.T) unix.Termios { term.smu.Lock(); defer term.smu.Unlock(); return now }
	opened, got, set, fg := openTTY, getTermios, setTermios, foreground
	openTTY = func() (*os.File, error) {
		fd, err := unix.Dup(fds[0])
		if err != nil {
			return nil, err
		}
		return os.NewFile(uintptr(fd), "/dev/tty"), nil
	}
	getTermios = func(int) (*unix.Termios, error) { term.smu.Lock(); defer term.smu.Unlock(); c := now; return &c, nil }
	setTermios = func(fd int, req uint, to *unix.Termios) error {
		term.smu.Lock()
		defer term.smu.Unlock()
		if term.refuse != nil && to.Lflag&unix.ECHO != 0 {
			return term.refuse
		}
		for buf := make([]byte, 256); req == setFlush; {
			if n, err := unix.Read(fd, buf); n <= 0 || err != nil {
				term.pending = nil
				break
			}
		}
		now, term.sets = *to, append(term.sets, req)
		return nil
	}
	foreground = func(int) (bool, error) { return !term.background.Load(), nil }
	t.Cleanup(func() {
		openTTY, getTermios, setTermios, foreground = opened, got, set, fg
		term.master.Close()
		unix.Close(fds[0])
	})
	go term.listen()
	return term
}

func (term *terminal) said() string {
	term.mu.Lock()
	defer term.mu.Unlock()
	return term.out.String()
}

// typing types s as a person does: at the pseudo-terminal's other end, and
// at the stand-in held back, as a terminal holds a line, until a line's end
// or Ctrl-D (\x04) releases it to the reader.
func (term *terminal) typing(t *testing.T, s string) {
	t.Helper()
	if term.held != nil {
		if _, err := term.master.WriteString(s); err != nil {
			t.Fatal(err)
		}
		return
	}
	term.smu.Lock()
	defer term.smu.Unlock()
	for _, c := range []byte(s) {
		switch c {
		case '\n':
			term.pending = append(term.pending, c)
			fallthrough
		case '\x04':
			if _, err := term.master.Write(term.pending); err != nil {
				t.Fatal(err)
			}
			term.pending = nil
		default:
			term.pending = append(term.pending, c)
		}
	}
}

// unread is how much the reader may read at once.
func (term *terminal) unread(t *testing.T) int {
	t.Helper()
	n, err := unix.IoctlGetInt(term.end, unreadReq)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// left is what was typed and not read, once the prompt has ended: what the
// stand-in holds, and on the pseudo-terminal the line a line's end then
// releases, read at its own end.
func (term *terminal) left(t *testing.T) string {
	t.Helper()
	if term.held == nil {
		term.smu.Lock()
		defer term.smu.Unlock()
		got, buf := string(term.pending), make([]byte, 256)
		for {
			n, err := unix.Read(term.end, buf)
			if n <= 0 || err != nil {
				return got
			}
			got += string(buf[:n])
		}
	}
	term.typing(t, "\n")
	buf := make([]byte, 256)
	if err := term.held.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	n, err := term.held.Read(buf)
	if err != nil {
		t.Fatalf("what the terminal holds: %v", err)
	}
	return strings.TrimSuffix(string(buf[:n]), "\n")
}

// typeAt types each line once the prompt has asked asked+i times, each
// prompt ending ": " and written once its settings are set.
func (term *terminal) typeAt(t *testing.T, asked int, lines ...string) {
	t.Helper()
	for i, line := range lines {
		term.await(t, asked+i+1)
		term.typing(t, line+"\n")
	}
}

func (term *terminal) await(t *testing.T, asked int) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); strings.Count(term.said(), ": ") < asked; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the prompt did not ask %d times: %q", asked, term.said())
		}
	}
}

type answered struct {
	answer string
	err    error
}

func ask(prompt string) chan answered {
	got := make(chan answered, 1)
	go func() {
		a, err := Ask(prompt)
		got <- answered{string(a), err}
	}()
	return got
}

// excluded is a Time Machine that excludes every folder.
type excluded struct{}

func (excluded) Excluded(context.Context, string) (bool, error) { return true, nil }
func (excluded) Exclude(string) error                           { return nil }

// A start with no terminal has no opener, so it leaves a sealed folder closed
// and asks nothing; on one, a wrong passphrase is said as wrong and asked
// again, three wrong answers end it with an error, and the right one opens
// the key; core dumps are turned off before each answer is asked, and where
// they cannot be nothing is asked. Which start asks is the test of this name
// in run, daemon, and credentialscmd.
func TestOnlyAReadAsksForThePassphrase(t *testing.T) {
	tm, work, off := credentials.TimeMachine, credentials.WorkFactor, coreDumpsOff
	offs := 0
	credentials.TimeMachine, credentials.WorkFactor, coreDumpsOff = excluded{}, 10, func() error { offs++; return nil }
	t.Cleanup(func() { credentials.TimeMachine, credentials.WorkFactor, coreDumpsOff = tm, work, off })
	base, _ := filepath.EvalSymlinks(t.TempDir())
	folder := credentials.Folder{Dir: filepath.Join(base, "credentials")}
	if err := folder.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	if err := folder.Encrypt([]byte("the passphrase of the folder"), nil); err != nil {
		t.Fatal(err)
	}
	was := openTTY
	openTTY = func() (*os.File, error) { return nil, os.ErrNotExist }
	if Opener() != nil || Terminal() {
		t.Error("an opener with no terminal")
	}
	openTTY = was
	term := newStandIn(t)
	if open := Opener(); open == nil {
		t.Fatal("no opener on a terminal")
	}
	got := make(chan error, 1)
	go func() { _, err := Unlock(folder, Tries); got <- err }()
	term.typeAt(t, 0, "wrong one, the first", "wrong one, the second", "wrong one, the third")
	if err := <-got; !errors.Is(err, credentials.ErrWrongPassphrase) || !strings.Contains(err.Error(), "wrong, 3 times") || strings.Count(term.said(), "The passphrase is wrong; again.") != 2 {
		t.Errorf("three wrong answers: %v\n%s", err, term.said())
	}
	keys := make(chan *credentials.Key, 1)
	go func() { key, _ := Unlock(folder, Tries); keys <- key }()
	term.typeAt(t, 3, "wrong one, the fourth", "the passphrase of the folder")
	if key := <-keys; key == nil {
		t.Error("the right answer after a wrong one opened no key")
	}
	if offs != 5 {
		t.Errorf("core dumps turned off %d times for five answers", offs)
	}
	coreDumpsOff = func() error {
		return errors.New("core dumps could not be turned off (refused), so no passphrase is asked")
	}
	said := term.said()
	if _, err := Unlock(folder, Tries); err == nil || !strings.Contains(err.Error(), "so no passphrase is asked") || term.said() != said {
		t.Errorf("core dumps that cannot be turned off: %v, said %q", err, strings.TrimPrefix(term.said(), said))
	}
}

// suspendChild makes the test binary the child of the suspend's real twin.
const suspendChild = "SAASY_TEST_PROMPT_SUSPEND"

// The passphrase read from the terminal with echo off while it asks, what was
// typed before it asked dropped, the terminal's settings as they were after
// an answer, after an interrupt and after a kill, each then acted on, and
// nothing typed and not read left after either; after a suspend, asked
// afresh, nothing read before it kept; an empty answer refused, and a new
// passphrase held to fifteen characters and two answers the same. On a
// pseudo-terminal, and on a stand-in where none can be opened, the stand-in
// refusing a prompt from a background job and saying a restore refused; and a
// suspend stopping the process as its own signal does, in a group a shell
// continues and not in an orphaned one.
func TestThePassphraseIsReadWithNoEcho(t *testing.T) {
	if os.Getenv(suspendChild) != "" {
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, syscall.SIGTSTP)
		signal.Stop(signals)
		suspend(syscall.SIGTSTP)
		os.Exit(0)
	}
	for _, c := range []struct {
		name string
		open func(*testing.T) *terminal
	}{{"a stand-in terminal", newStandIn}, {"a pseudo-terminal", newPTY}} {
		t.Run(c.name, func(t *testing.T) { askAt(t, c.open(t)) })
	}
	t.Run("a suspend, as its own signal stops", func(t *testing.T) {
		for _, c := range []struct {
			group string
			attr  *syscall.SysProcAttr
			stops bool
		}{
			{"a group of its own, as a shell's job", &syscall.SysProcAttr{Setpgid: true}, true},
			{"an orphaned group, as a tmux pane's own command", &syscall.SysProcAttr{Setsid: true}, false},
		} {
			cmd := exec.Command(os.Args[0], "-test.run=^TestThePassphraseIsReadWithNoEcho$")
			cmd.Env, cmd.SysProcAttr = append(os.Environ(), suspendChild+"=1"), c.attr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var ws syscall.WaitStatus
			_, err := syscall.Wait4(cmd.Process.Pid, &ws, syscall.WUNTRACED, nil)
			// Stopped by hand: on BSD, WaitStatus.Stopped is false for SIGSTOP.
			stopped := err == nil && ws&0xff == 0x7f
			if stopped {
				_ = syscall.Kill(cmd.Process.Pid, syscall.SIGCONT)
				_, err = syscall.Wait4(cmd.Process.Pid, &ws, 0, nil)
			}
			if stopped != c.stops || err != nil || !ws.Exited() || ws.ExitStatus() != 0 {
				t.Errorf("in %s: stopped %v, then %#x, %v", c.group, stopped, ws, err)
			}
		}
	})
}

func askAt(t *testing.T, term *terminal) {
	before := term.settings(t)
	if before.Lflag&unix.ECHO == 0 {
		t.Fatalf("the terminal starts with echo off: %#x", before.Lflag)
	}
	term.typing(t, "typed-ahead\n")
	got := ask("Passphrase: ")
	term.await(t, 1)
	during := term.settings(t)
	term.typeAt(t, 0, "a passphrase typed at the prompt")
	a := <-got
	if a.err != nil || a.answer != "a passphrase typed at the prompt" {
		t.Errorf("the answer: %q, %v", a.answer, a.err)
	}
	if during.Lflag&(unix.ECHO|unix.ECHONL) != 0 || during.Lflag&(unix.ICANON|unix.ISIG) != unix.ICANON|unix.ISIG || during.Iflag&unix.ICRNL == 0 {
		t.Errorf("while it asks the terminal's settings are %+v", during)
	}
	if after := term.settings(t); after != before {
		t.Errorf("after an answer the settings are %+v, and were %+v", after, before)
	}
	if strings.Contains(term.said(), "a passphrase typed") {
		t.Errorf("the answer was echoed: %q", term.said())
	}
	if term.held == nil && !slices.Equal(term.sets, []uint{setFlush, setFlush}) {
		t.Errorf("the settings were set by %#x, not each time by the call that drops what was typed", term.sets)
	}

	// An interrupt, then a kill another process sends with part of a line
	// typed: the settings put back, nothing typed left for the terminal's
	// next reader, and each signal raised again for whatever waits for it,
	// here the test's own.
	for i, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		raised := make(chan os.Signal, 2)
		signal.Notify(raised, sig)
		got = ask("Passphrase: ")
		term.await(t, 2+i)
		term.typing(t, "half-typed passph")
		time.Sleep(50 * time.Millisecond)
		if err := syscall.Kill(os.Getpid(), sig); err != nil {
			t.Fatal(err)
		}
		if a := <-got; a.err == nil || !strings.Contains(a.err.Error(), sig.String()+" stopped the prompt") || a.answer != "" {
			t.Errorf("a prompt stopped by %v: %q, %v", sig, a.answer, a.err)
		}
		if after := term.settings(t); after != before {
			t.Errorf("after %v the settings are %+v, and were %+v", sig, after, before)
		}
		if left := term.left(t); left != "" {
			t.Errorf("after %v the terminal holds %q for its next reader", sig, left)
		}
		for seen := 0; seen < 2; seen++ {
			select {
			case <-raised:
			case <-time.After(5 * time.Second):
				t.Fatalf("%v was not raised again (%d seen)", sig, seen)
			}
		}
		signal.Stop(raised)
	}

	// A partial answer released by Ctrl-D and read, then a suspend and a
	// continue: asked afresh, and the answer is the new line alone.
	var suspended []syscall.Signal
	stops := suspend
	suspend = func(sig syscall.Signal) { suspended = append(suspended, sig) }
	defer func() { suspend = stops }()
	got = ask("Passphrase: ")
	term.await(t, 4)
	term.typing(t, "stale part\x04")
	for end := time.Now().Add(5 * time.Second); term.unread(t) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the released part was not read")
		}
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTSTP); err != nil {
		t.Fatal(err)
	}
	term.typeAt(t, 4, "the new line")
	if a := <-got; a.answer != "the new line" || a.err != nil || !slices.Equal(suspended, []syscall.Signal{syscall.SIGTSTP}) {
		t.Errorf("after a suspend: %q, %v, suspended by %v", a.answer, a.err, suspended)
	}
	if after := term.settings(t); after != before {
		t.Errorf("after a suspend the settings are %+v, and were %+v", after, before)
	}

	// An empty answer, and a new passphrase's two rules, its characters
	// counted, never its bytes.
	got = ask("Passphrase: ")
	term.typeAt(t, 5, "")
	if a := <-got; a.err == nil || !strings.Contains(a.err.Error(), "no passphrase was typed") {
		t.Errorf("an empty answer: %v", a.err)
	}
	asked := 6
	for _, c := range []struct {
		lines []string
		want  string
		says  string
	}{
		{[]string{"fourteen chars"}, "", "is 14 characters, and it is at least 15"},
		{[]string{"fourteen ✓ ch!"}, "", "is 14 characters, and it is at least 15"},
		{[]string{"fifteen chars!!", "fifteen chars!?"}, "", "the two answers differ"},
		{[]string{"fifteen ✓ chars", "fifteen ✓ chars"}, "fifteen ✓ chars", ""},
	} {
		got := make(chan answered, 1)
		go func() {
			a, err := AskNew("New passphrase")
			got <- answered{string(a), err}
		}()
		term.typeAt(t, asked, c.lines...)
		asked += len(c.lines)
		a := <-got
		if a.answer != c.want || (a.err == nil) != (c.says == "") || a.err != nil && !strings.Contains(a.err.Error(), c.says) {
			t.Errorf("%q: %q, %v", c.lines, a.answer, a.err)
		}
	}
	if after := term.settings(t); after != before {
		t.Errorf("after the new passphrase the settings are %+v, and were %+v", after, before)
	}
	if term.held != nil {
		return
	}

	// From a background job: refused before anything is set or asked.
	term.background.Store(true)
	sets := len(term.sets)
	if _, err := Ask("Passphrase: "); err == nil || !strings.Contains(err.Error(), "bring it to the foreground") || len(term.sets) != sets || strings.Count(term.said(), ": ") != asked {
		t.Errorf("from the background: %v, %d sets", err, len(term.sets)-sets)
	}
	term.background.Store(false)
	// A restore the terminal refuses: the answer dropped, and how echo comes
	// back said.
	term.smu.Lock()
	term.refuse = errors.New("refused")
	term.smu.Unlock()
	got = ask("Passphrase: ")
	term.typeAt(t, asked, "an answer")
	if a := <-got; a.answer != "" || a.err == nil || !strings.Contains(a.err.Error(), "its echo may be off, and `stty sane` puts it back") {
		t.Errorf("a restore refused: %q, %v", a.answer, a.err)
	}
}
