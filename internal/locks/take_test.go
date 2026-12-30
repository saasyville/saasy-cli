package locks

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func once(string) bool { return false }

// asNoRoot skips a test of what a file's mode refuses, which refuses root
// nothing.
func asNoRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root opens a file whatever its mode")
	}
}

func TestALockTakenToReadMakesNothingAndWritesNothing(t *testing.T) {
	asNoRoot(t)
	dir := filepath.Join(t.TempDir(), "locks")
	path := filepath.Join(dir, "a.lock")
	if f, _, err := TakeToRead(path, "the lock", once); f != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a lock with no folder: %v, %v", f, err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the look made the lock's folder: %v", err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if f, _, err := TakeToRead(path, "the lock", once); f != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a lock with no file: %v, %v", f, err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the look made the lock's file: %v", err)
	}
	if err := os.WriteFile(path, []byte("its last holder\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	f, _, err := TakeToRead(path, "the lock", once)
	if err != nil {
		t.Fatalf("a lock whose file can only be read: %v", err)
	}
	defer f.Close()
	if look := LookAt(path, "the lock"); look.State != Held || look.Line != "its last holder\n" {
		t.Errorf("the lock, taken to read: %+v", look)
	}
	if _, who, err := TakeToRead(path, "the lock", once); !errors.Is(err, syscall.EWOULDBLOCK) || who != "its last holder" {
		t.Errorf("a second that takes it to read: held by %q, %v", who, err)
	}
	if err := Write(f, "another\n"); err == nil {
		t.Error("a lock taken to read was written")
	}
}

// Only a file that opens for reading and not for writing is said to be so: one
// that opens for neither, and one that is no file, have another end to mend.
func TestALockThatCanBeReadAndNotWrittenIsToldFromOneThatOpensForNothing(t *testing.T) {
	asNoRoot(t)
	dir := t.TempDir()
	for name, c := range map[string]struct {
		put      func(path string) error
		readOnly bool
	}{
		"can be read":       {func(path string) error { return os.WriteFile(path, nil, 0o400) }, true},
		"opens for nothing": {func(path string) error { return os.WriteFile(path, nil, 0) }, false},
		"is a folder":       {func(path string) error { return os.Mkdir(path, 0o700) }, false},
		"is a link to one":  {func(path string) error { return os.Symlink(filepath.Join(dir, "can be read"), path) }, false},
	} {
		path := filepath.Join(dir, name)
		if err := c.put(path); err != nil {
			t.Fatal(err)
		}
		_, _, taken := Take(path, "the lock", once)
		_, opened := Open(path, os.O_RDWR, "the lock")
		for how, err := range map[string]error{"taken": taken, "opened": opened} {
			if err == nil || errors.Is(err, ErrReadOnly) != c.readOnly {
				t.Errorf("a lock whose file %s, %s: %v", name, how, err)
			}
		}
	}
	if _, err := Open(filepath.Join(dir, "opens for nothing"), os.O_RDONLY, "the lock"); err == nil || errors.Is(err, ErrReadOnly) {
		t.Errorf("a file that cannot be read, opened to read: %v", err)
	}
}
