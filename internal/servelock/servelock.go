// Package servelock is the project's serve lock on this machine: one daemon
// of a project per machine, held on an open file, and the way a command on
// the daemon's machine wakes it. It is its own package so that the ticket
// commands, which the daemon's package imports, can wake the daemon without
// importing it.
package servelock

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/saasyville/saasy-cli/internal/config"
)

// Acquire takes the project's serve lock on this machine, or refuses naming
// the daemon that holds it. One daemon of a project runs on a machine: the
// lease at the remote tells machines apart, and this lock tells processes
// on one machine apart.
//
// The lock is held on the open file, as a run's are (run/runlocks.go): the
// operating system drops it when the process ends, however it ends, so a
// daemon killed with -9 leaves nothing to clear by hand. The file holds the
// process's ID, which Wake reads.
func Acquire(p config.Paths, project string) (release func(), err error) {
	path := p.ServeLock(project)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("making the project's folder: %w", err)
	}
	// Never through a link: the file is written to.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening the serve lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		defer f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			held, _ := io.ReadAll(io.LimitReader(f, 512))
			who := "it has not said which yet"
			if pid, since, ok := Parse(held); ok {
				who = fmt.Sprintf("process %d, since %s", pid, since.Local().Format("2006-01-02 15:04"))
			}
			return nil, fmt.Errorf("a daemon of this project is already running on this machine (%s); one `saasy serve` per project per machine. Stop it first, or use it", who)
		}
		return nil, fmt.Errorf("taking the serve lock %s: %w", path, err)
	}
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt([]byte(fmt.Sprintf("pid %d\nsince %s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339))), 0)
	}
	return func() { _ = f.Close() }, nil
}

// Parse reads what a serve lock holds: the daemon's process ID and when it
// started. ok is false for a file that holds something else.
func Parse(raw []byte) (pid int, since time.Time, ok bool) {
	for _, line := range strings.Split(string(raw), "\n") {
		key, value, found := strings.Cut(strings.Map(func(r rune) rune {
			if unicode.IsPrint(r) {
				return r
			}
			return -1
		}, line), " ")
		if !found {
			continue
		}
		switch key {
		case "pid":
			n, err := strconv.Atoi(value)
			if err != nil || n <= 0 {
				return 0, time.Time{}, false
			}
			pid = n
		case "since":
			t, err := time.Parse(time.RFC3339, value)
			if err != nil {
				return 0, time.Time{}, false
			}
			since = t
		}
	}
	return pid, since, pid > 0
}

// WakeSignal is what a command sends the daemon after a write: the daemon
// ticks at once.
const WakeSignal = syscall.SIGUSR1

// Wake sends the project's daemon on this machine its wake signal, when one
// is running, and reports whether it did. A signal that cannot be sent is
// nothing: the daemon ticks within a minute anyway.
//
// The lock file keeps its process ID after the daemon is gone, and the wake
// signal ends a process that does not expect it, so nothing is signalled
// unless the lock is still held: a shared lock that can be taken says the
// file's number is nobody's now.
func Wake(p config.Paths, project string) bool {
	f, _ := heldLock(p, project)
	if f == nil {
		return false
	}
	defer f.Close()
	held, err := io.ReadAll(io.LimitReader(f, 512))
	if err != nil {
		return false
	}
	pid, _, ok := Parse(held)
	if !ok || pid == os.Getpid() {
		return false
	}
	return syscall.Kill(pid, WakeSignal) == nil
}

// Serving reports whether a daemon of the project runs on this machine, by its
// serve lock, and wakes nothing. Where the lock cannot be looked at, it says
// that none does, as Wake wakes none.
func Serving(p config.Paths, project string) bool {
	serving, _ := Look(p, project)
	return serving
}

// Look is Serving for a reader that says why the lock could not be looked at.
func Look(p config.Paths, project string) (serving bool, err error) {
	f, err := heldLock(p, project)
	if f == nil {
		return false, err
	}
	f.Close()
	return true, nil
}

// heldLock is the project's serve lock, open to read, where another holds it,
// and nil where nobody does. The error is a lock that cannot be looked at.
func heldLock(p config.Paths, project string) (*os.File, error) {
	path := p.ServeLock(project)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the serve lock: %w", err)
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return f, nil
	}
	// Taken, so nobody held it, and closing it lets go of it.
	f.Close()
	if err != nil {
		return nil, fmt.Errorf("the serve lock %s: %w", path, err)
	}
	return nil, nil
}
