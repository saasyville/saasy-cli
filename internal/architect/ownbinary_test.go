package architect

import (
	"os"
	"path/filepath"
	"testing"
)

// The binary the Architect's tmux session is made with (ownBinary) is the
// running binary's own file, never a saasy the PATH finds: with another first
// on the PATH, it is the test binary's file, and the other is never run. That
// the session's command line starts with it is
// TestArchitectStartsTheSessionSaasyNeeds's.
func TestTheBinaryTheTmuxSessionIsMadeWithIsItsOwnFileNeverThePaths(t *testing.T) {
	bin, mark := t.TempDir(), filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(filepath.Join(bin, "saasy"), []byte("#!/bin/sh\n: > '"+mark+"'\nexit 64\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ownBinary(); err != nil || got != self {
		t.Errorf("the tmux session starts %q, %v; want the test binary's file %s", got, err, self)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the saasy first on the PATH was run")
	}
}
