package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/saasyville/saasy-cli/internal/pin"
)

// The program the daemon reads at its start (readProgram) is the running
// binary's own file by its absolute path, never a saasy the PATH finds: with
// another first on the PATH, the program read is the test binary's file and
// its hash, and the other is never run. That a run the daemon starts is
// started from the program's path is
// TestTheDispatcherPicksLaunchesHoldsAndStops's.
func TestTheProgramTheDaemonReadsIsItsOwnFileNeverThePaths(t *testing.T) {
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
	prog, err := readProgram()
	if err != nil {
		t.Fatal(err)
	}
	if want, err := pin.HashFile(self); err != nil || prog.Path != self || prog.SHA256 != want {
		t.Errorf("the daemon's program is %+v, %v; want the test binary's file %s", prog, err, self)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the saasy first on the PATH was run")
	}
}
