package locks

import (
	"errors"
	"fmt"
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
		return nil, "", fmt.Errorf("opening %s: %w", what, err)
	}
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
