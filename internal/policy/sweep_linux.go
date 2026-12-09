//go:build linux

package policy

import (
	"os"
	"strconv"
)

// eachPID calls f with the ID of every process /proc shows. Inside the
// sandbox runtime's own process namespace those are the processes of the
// boundary. Not yet run: builder runs are macOS only.
func eachPID(f func(pid int)) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	for _, e := range entries {
		if pid, err := strconv.Atoi(e.Name()); err == nil {
			f(pid)
		}
	}
}
