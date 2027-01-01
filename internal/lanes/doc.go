// Package lanes says which tickets may run, and which gates and checks of merged
// tests may run their commands: who holds each lane of a repository and of this
// machine, whether one is free, and what waits for one, in what order. Its command
// shows that, and changes how many lanes of each kind this machine has.
package lanes

// What the errors of every kind of lane say to do. Each is whole for one that
// only looks at the lanes; a run refused for it adds thenRun.
const (
	mendRead = "mend what keeps saasy from reading it"
	mendMake = "mend what keeps saasy from making or writing it"
	// mendWrite is of a file that can be read and not written (locks.ErrReadOnly).
	mendWrite = "mend the owner or the mode of its file, which saasy can read and not write, or the disk where that is mounted read-only"
	thenRun   = ", then start the run again"
)
