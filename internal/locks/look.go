package locks

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// A look at a lock that another process may hold, and its answer.

type State string

const (
	// Free is a lock that nobody holds, its file there or not.
	Free State = "free"
	Held State = "held"
	// NotKnown is a lock that cannot be looked at: somebody may hold it, and
	// may not. Whoever needs it free waits or refuses, and nobody takes it for
	// free, nor counts it among those held.
	NotKnown State = "not known"
)

// LineMax bounds what is read of a lock's line.
const LineMax = 512

// Look is a look at a lock.
type Look struct {
	State State
	// NoFile is set where the lock is free because no file is there. A caller
	// that asked the path again could find what was put there since.
	NoFile bool
	// Line is what the holder of a held lock wrote (Write). For the moment
	// between a holder's taking of the lock and its writing of it, it is empty or
	// the line of an earlier holder.
	Line string
	// Err is why the lock is not known, or why the line of a held one could not
	// be read.
	Err error
}

// LookAt looks at the lock at path, which its errors call what, and waits for
// nothing. It holds a free lock for an instant, so whoever takes a lock tries
// one it finds held again (FewTries).
func LookAt(path, what string) Look {
	f, err := Open(path, os.O_RDONLY, what)
	if errors.Is(err, os.ErrNotExist) {
		return Look{State: Free, NoFile: true}
	}
	if err != nil {
		return Look{State: NotKnown, Err: err}
	}
	defer f.Close()
	return Try(f)
}

// Try looks at the lock of the open file f, and holds it from then on where
// it was free: a flock belongs to the open file, so closing f lets go of it,
// and of nothing that another holds.
func Try(f *os.File) Look {
	switch err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); {
	case err == nil:
		return Look{State: Free}
	case !errors.Is(err, syscall.EWOULDBLOCK):
		return Look{State: NotKnown, Err: fmt.Errorf("probing the lock %s: %w", f.Name(), err)}
	}
	return heldLook(f)
}

// heldLook is the look at a lock that another process holds, f its file.
func heldLook(f *os.File) Look {
	raw := make([]byte, LineMax)
	n, err := f.ReadAt(raw, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return Look{State: Held, Err: fmt.Errorf("reading the lock %s: %w", f.Name(), err)}
	}
	return Look{State: Held, Line: string(raw[:n])}
}

// Holder is who holds a held lock, by its line, as a refusal names them, or why
// the line could not be read.
func (l Look) Holder() string {
	if l.Err != nil {
		return "its line could not be read: " + l.Err.Error()
	}
	return saidBy(l.Line)
}

// saidBy is a held lock's line as a refusal names its holder.
func saidBy(line string) string {
	if who := strings.TrimSpace(printable(line)); who != "" {
		return who
	}
	return "it has not said which yet"
}

// printable makes a space of every character that a reader does not see.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if cli.Unseen(r) {
			return ' '
		}
		return r
	}, s)
}

// Open opens the lock file at path, which its errors call what: no link
// followed, and no wait on something that is not a file. One that flag opens for
// writing and that opens for reading alone is ErrReadOnly.
func Open(path string, flag int, what string) (*os.File, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		if flag&(os.O_WRONLY|os.O_RDWR) != 0 {
			err = orReadOnly(path, err)
		}
		return nil, fmt.Errorf("opening %s %s: %w", what, path, err)
	}
	info, err := f.Stat()
	if err == nil && info.Mode().IsRegular() {
		return f, nil
	}
	f.Close()
	if err != nil {
		return nil, fmt.Errorf("looking at %s %s: %w", what, path, err)
	}
	return nil, fmt.Errorf("%s %s is not a plain file", what, path)
}
