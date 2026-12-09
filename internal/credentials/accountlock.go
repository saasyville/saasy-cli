package credentials

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/saasyville/saasy-cli/internal/config"
)

// A subscription account's lock (config.Paths.LoginLock) keeps a sign-in and
// a removal of the account from signing its folder out under a run, and a
// run from starting on a folder being signed out or in: every run on the
// account shares it from before its claim until its session has ended and
// its history has left the folder; `saasy login claude` and its --remove
// hold it alone from before they look for a run until they end. Neither
// waits for it. It is a flock on the open file, which the system lets go
// when the process ends, however it ends, and its descriptor is closed on
// exec, so no program its holder starts holds it.

// ErrAccountLocked is an account's lock asked for and held the other way: by
// a run, for a sign-in or a removal, or by a sign-in or a removal, for a run
// or another of them.
var ErrAccountLocked = errors.New("the account's lock is held")

// LockAccount takes the subscription account's lock alone, as a sign-in or a
// removal of it does: ErrAccountLocked while a run or another sign-in holds
// it. release lets it go, and is safe to call more than once.
func LockAccount(p config.Paths, account string) (release func(), err error) {
	return takeAccount(p, account, syscall.LOCK_EX)
}

// ShareAccount takes the subscription account's lock shared, as a run on it
// does: ErrAccountLocked while a sign-in or a removal holds it, and taken
// beside any other run's. release lets it go, and is safe to call more than
// once.
func ShareAccount(p config.Paths, account string) (release func(), err error) {
	return takeAccount(p, account, syscall.LOCK_SH)
}

// SignInGoing reports whether a sign-in or a removal holds the subscription
// account's lock, as the daemon's pick asks it: the lock tried shared and let
// go at once, with nothing made where the lock or the logins folder is not
// there, which no one then holds.
func SignInGoing(p config.Paths, account string) (bool, error) {
	f, err := openAccountLock(p.LoginLock(account), false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	return flockAccount(f, syscall.LOCK_SH, p.LoginLock(account))
}

// takeAccount takes the account's lock how (takeLock).
func takeAccount(p config.Paths, account string, how int) (func(), error) {
	return takeLock(p.Root, p.LoginLock(account), how)
}

// takeLock takes the lock at path, under saasy's root, how, after each
// folder from the root down to the lock's is made where it is not there
// (makeOwnFolders), the lock made 0600 where missing.
func takeLock(root, path string, how int) (func(), error) {
	if err := makeOwnFolders(root, filepath.Dir(path)); err != nil {
		return nil, err
	}
	f, err := openAccountLock(path, true)
	if err != nil {
		return nil, err
	}
	held, err := flockAccount(f, how, path)
	if err != nil || held {
		f.Close()
		if held {
			err = ErrAccountLocked
		}
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(func() { f.Close() }) }, nil
}

// flockAccount tries the lock on f how without waiting, and reports whether
// it is held the other way; one it takes is kept by f until f is closed.
func flockAccount(f *os.File, how int, path string) (held bool, err error) {
	switch err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); {
	case errors.Is(err, syscall.EWOULDBLOCK):
		return true, nil
	case err != nil:
		return false, fmt.Errorf("trying the account's lock %s: %w", path, err)
	}
	return false, nil
}

// openAccountLock opens the account's lock at path, made where missing when
// create is set: a plain file at its own place, never through a link and
// never waiting on what is not a file; anything else there is refused, named,
// and left as it is.
func openAccountLock(path string, create bool) (*os.File, error) {
	flags := os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if create {
		flags |= os.O_CREATE
	}
	f, err := os.OpenFile(path, flags, 0o600)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, err
	case err != nil:
		return nil, fmt.Errorf("the account's lock %s could not be opened as a plain file at its own place (%w): a person looks at it", path, err)
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("the account's lock %s is not a plain file: a person looks at it", path)
	}
	return f, nil
}
