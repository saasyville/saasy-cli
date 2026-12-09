package daemon

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/saasyville/saasy-cli/internal/pin"
)

// Program is the daemon's own program file as it was read at start: its
// path, every link resolved, and the hash of its content. Every child the
// daemon starts is started from this path, and only while the file still
// hashes the same: a `make install` while serving changes the file, and a
// daemon that started from one program must not start children from
// another it has not read: the reasoning of the vendor CLI's pin
// (internal/pin), applied to saasy itself.
type Program struct {
	Path   string
	SHA256 string
}

// RememberProgram finds the running program's file and hashes it.
func RememberProgram() (Program, error) {
	exe, err := os.Executable()
	if err != nil {
		return Program{}, fmt.Errorf("finding saasy's own program file: %w", err)
	}
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return Program{}, fmt.Errorf("resolving saasy's own program file %s: %w", exe, err)
	}
	return rememberProgram(real)
}

func rememberProgram(path string) (Program, error) {
	sum, err := pin.HashFile(path)
	if err != nil {
		return Program{}, fmt.Errorf("hashing saasy's own program file %s: %w", path, err)
	}
	return Program{Path: path, SHA256: sum}, nil
}

// Stale reports whether the file at the program's path no longer holds what
// was read at start: changed, replaced, or gone. An error reading it is
// stale too, with the reason.
func (p Program) Stale() (bool, error) {
	if real, err := filepath.EvalSymlinks(p.Path); err != nil || real != p.Path {
		return true, fmt.Errorf("%s is gone or is no longer a file at its own place", p.Path)
	}
	sum, err := pin.HashFile(p.Path)
	if err != nil {
		return true, err
	}
	return sum != p.SHA256, nil
}
