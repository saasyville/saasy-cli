package daemon

import (
	"errors"
	"time"
)

// procFacts are what the kernel's process table says of one process: what
// the reconcile confirms a run's process by before it counts or signals it
// after a restart, and never what `ps` prints.
type procFacts struct {
	PID, PPID, PGID int
	// RUID and EUID are its real and effective users.
	RUID, EUID int
	// Started is when it started, by the wall clock.
	Started time.Time
	// Zombie is a process that has ended and is not yet reaped.
	Zombie bool
}

// errNoProcess is the answer for a process ID no process has.
var errNoProcess = errors.New("no such process")

// processTable reads the kernel's process table: kernelProcs on this
// machine, one form per system (procfacts_darwin.go; the Linux form, from
// /proc, is not built yet), and a stand-in in a test.
type processTable interface {
	facts(pid int) (procFacts, error)
	// group lists a process group's members, zombies among them; none for a
	// group with no member.
	group(pgid int) ([]procFacts, error)
	// args is a process's command line, its program's name first: an error
	// for another user's process and for one that is exiting.
	args(pid int) ([]string, error)
}
