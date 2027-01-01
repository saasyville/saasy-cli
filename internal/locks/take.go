package locks

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// How a lock is taken and its line written.

const (
	// Tries is how many times FewTries has a lock tried in all.
	Tries = 3
	// Pause is the wait between two tries of a lock: an instant of a look's,
	// many times over.
	Pause = 100 * time.Millisecond
)

// ErrReadOnly is of a lock whose file can be read and not written. What mends it
// is then the file's own owner, mode, or disk, and not the way to it.
var ErrReadOnly = errors.New("it can be read, and not written")

// Take takes the lock at path, what for a refusal's words, made with
// its folder where it is not there and never through a link, since its file is
// written to; tried at once and then again for as long as again, handed what
// the holder's line says, says so, again doing whatever waiting it does.
// Taken, f holds it until closed, and its line stays the last holder's until
// one is written (Write); held by another past again, the error is
// syscall.EWOULDBLOCK and who what the holder's line says.
func Take(path, what string, again func(who string) bool) (f *os.File, who string, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, "", fmt.Errorf("making the folder of %s: %w", what, err)
	}
	if f, err = os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600); err != nil {
		return nil, "", fmt.Errorf("opening %s: %w", what, orReadOnly(path, err))
	}
	return taken(f, what, again)
}

// TakeToRead is Take for one that writes no line: it opens the file for reading
// alone and makes nothing, so that a lock whose file is not there is
// fs.ErrNotExist, and held by nobody.
func TakeToRead(path, what string, again func(who string) bool) (f *os.File, who string, err error) {
	if f, err = Open(path, os.O_RDONLY, what); err != nil {
		return nil, "", err
	}
	return taken(f, what, again)
}

// taken takes the lock of the open file f, which it closes where it does not.
func taken(f *os.File, what string, again func(who string) bool) (_ *os.File, who string, err error) {
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			break
		}
		if who = heldLook(f).Holder(); !again(who) {
			break
		}
	}
	if err != nil {
		defer f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, who, err
		}
		return nil, "", fmt.Errorf("taking %s: %w", what, err)
	}
	return f, "", nil
}

// LetGo closes f and frees its lock at once. Closing it alone would leave the lock
// held for as long as a program that this process is just starting still has its
// copy of every open file. A lock handed to another process is closed and never let
// go of so, since that would free it under that process too.
func LetGo(f *os.File) error {
	return errors.Join(syscall.Flock(int(f.Fd()), syscall.LOCK_UN), f.Close())
}

// orReadOnly is err, of an opening of path for writing, and ErrReadOnly beside
// it where the file opens for reading.
func orReadOnly(path string, err error) error {
	if !errors.Is(err, fs.ErrPermission) && !errors.Is(err, syscall.EROFS) {
		return err
	}
	f, rerr := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if rerr != nil {
		return err
	}
	f.Close()
	return fmt.Errorf("%w (%w)", err, ErrReadOnly)
}

// FewTries is Take's again for one that waits for no holder but another's look:
// Tries tries in all, wait between them.
func FewTries(wait func()) (again func(who string) bool) {
	tries := 0
	return func(string) bool {
		if tries++; tries == Tries {
			return false
		}
		wait()
		return true
	}
}

// Wait waits for a Pause.
func Wait() { time.Sleep(Pause) }

// Write writes line into the lock f, in the place of what was there.
func Write(f *os.File, line string) error {
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err := f.WriteAt([]byte(line), 0)
	return err
}
