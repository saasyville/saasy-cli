//go:build darwin

package policy

// pidMax is the highest process ID macOS gives out.
const pidMax = 99999

// eachPID calls f with every process ID there can be. Trying each number is
// quicker than it sounds, some thirty milliseconds, and it asks nothing of
// the sandbox: a list of processes is one more thing a profile may or may
// not let a process read.
func eachPID(f func(pid int)) {
	for pid := 2; pid <= pidMax; pid++ {
		f(pid)
	}
}
