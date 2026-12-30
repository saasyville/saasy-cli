// Package lanes says which tickets may run: who holds each lane of a repository
// and of this machine, whether one is free, and which tickets wait, in what order.
package lanes

// What a run and its lanes say alike of a lock.
const (
	// RunLockName is what errors call the file of a lock that a run holds.
	RunLockName = "the run lock"
	// MendTheRead is what to do where a lock or a pause could not be looked at, and
	// MendTheFile where a lock could not be made, taken, or written.
	MendTheRead = "mend what keeps saasy from reading it, then start the run again"
	MendTheFile = "mend what keeps saasy from making or writing it, then start the run again"
)
