//go:build darwin

package policy

import (
	"os"
	"testing"
)

// A sweep on macOS tries every process ID there can be, each once and in
// order, this process's own among them and never 0 or 1.
func TestSweepTriesEveryProcessID(t *testing.T) {
	count, last, self := 0, 1, false
	eachPID(func(pid int) {
		if pid != last+1 {
			t.Fatalf("after %d came %d", last, pid)
		}
		count, last = count+1, pid
		self = self || pid == os.Getpid()
	})
	if count != pidMax-1 || last != pidMax || !self {
		t.Errorf("tried %d IDs up to %d, this process among them %v; want 2 to %d", count, last, self, pidMax)
	}
}
