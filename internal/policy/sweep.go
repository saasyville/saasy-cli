package policy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Confined is what a process inside a boundary is handed so that it can
// show, before it stops anything, that it is inside one that confines
// signals: Outside, the ID of a process of the same user that is outside the
// boundary, which is the launcher's own; and Closed, a folder that exists
// and that the boundary closes to reading, the home directory.
type Confined struct {
	Outside int
	Closed  string
}

// Args are the flags a command inside the boundary takes a Confined by.
func (c Confined) Args() []string {
	return []string{"--outside-pid", strconv.Itoa(c.Outside), "--closed", c.Closed}
}

// How a sweep goes on: a pass over every process ID, a short pause, and
// again until a pass stops nothing new. A process that keeps starting others
// is given up on after the last pass, and the sweep says so. Before the first
// pass, when the program had ended by itself, what it was still taking down
// is given sweepSettle to go: a helper that ends by itself a moment after the
// program is not something the program left running.
const (
	sweepPasses = 50
	sweepPause  = 20 * time.Millisecond
	sweepSettle = 500 * time.Millisecond
)

// sweepSleep is how a sweep waits, before its first pass and between passes;
// a test sets it.
var sweepSleep = time.Sleep

// ErrNotConfined is a sweep's refusal: this process could not show that it
// is inside a boundary that confines signals, and has stopped nothing.
var ErrNotConfined = errors.New("not shown to be inside a boundary that confines signals; nothing was stopped")

// Proof is what a process inside a boundary holds from its start to the
// moment it sweeps: whether it showed, when it started, that it is confined.
type Proof struct {
	c   Confined
	s   sweeper
	err error
}

// ProveConfined is called by a process inside a boundary as the first thing
// it does, before it starts the program it is there to wrap: it tries the
// two things a Confined names and keeps what came of it for Sweep.
//
// The time matters. With no sandbox around it, a process may signal every
// process of the user, so a sweep must never run unconfined; and what shows
// confinement is that a signal to the launcher, and a look into the home
// directory, are each refused with the operating system's "operation not
// permitted", which is a sandbox's answer. Without a sandbox the first can
// only be refused that way when the launcher's number has passed to a
// process of another user, which cannot be so while the launcher is alive,
// and it is alive when it has just started this process. A sandbox cannot be
// shed, so what was shown at the start still holds when the program ends,
// whatever has become of the launcher by then.
func ProveConfined(c Confined) *Proof {
	s := sweeper{
		self: os.Getpid(), parent: os.Getppid(),
		each: eachPID, kill: syscall.Kill,
		// Only "no such process" says a process has ended. Any other answer,
		// a refusal among them, leaves it to the signal itself, which the
		// sandbox decides: a sandbox that refused this question about its own
		// processes would otherwise make every one of them look ended, and
		// the sweep would stop nothing and say nothing.
		alive:  func(pid int) bool { _, err := syscall.Getpgid(pid); return !errors.Is(err, syscall.ESRCH) },
		list:   func(dir string) error { _, err := os.ReadDir(dir); return err },
		pause:  func() { sweepSleep(sweepPause) },
		settle: func() { sweepSleep(sweepSettle) },
	}
	return &Proof{c: c, s: s, err: s.confined(c, false)}
}

// Sweep is called when what the boundary was made for has ended: the session,
// or a gate command. It stops every process this one is allowed to signal, its
// own and its parent's aside, and returns how many there were. ended says
// whether the program had ended by itself; if not, the program and what it was
// running are among what is stopped.
//
// The sandbox is what says which processes those are. Its profile lets a
// process signal only processes in the same sandbox, so from inside, "what I
// may signal" is "what was started in here", whatever process group or
// session a process has moved to and whatever program it is; a process
// cannot leave its sandbox. Seen from inside a sandbox of this kind: of some
// 950 processes on the machine, the four in the sandbox could be signalled,
// one of them a child that had left for a session of its own, and every
// other was refused.
//
// The kill of the process group a launcher made does not do this: the vendor
// runs a session's commands in process groups of their own, and a child can
// still be running after its session has ended by itself.
//
// It stops nothing unless confinement was shown at the start
// (ProveConfined), and is shown again now: the look into the closed folder
// must still be refused, and the signal to the process outside must be
// refused or find that process gone, which the launcher may be by now. If
// that process can be signalled, or anything fails some other way, the
// sweep returns ErrNotConfined.
//
// What it does not reach: nothing inside. A process in here can stop this
// one before it sweeps, or start another behind the pass and end itself
// ahead of it, each of which takes intent, and leaves what the boundary
// already holds.
func (p *Proof) Sweep(ended bool) (int, error) {
	if p.err != nil {
		return 0, p.err
	}
	return p.s.sweep(p.c, ended)
}

// sweeper is a sweep with the operating system named, so that a test can
// stand in for it: a test must never run a sweep against real processes
// from inside a sandbox, where it would stop everything around itself.
type sweeper struct {
	self, parent int
	// each calls f with every process ID worth trying.
	each func(f func(pid int))
	kill func(pid int, sig syscall.Signal) error
	// alive reports whether a process is there to be stopped. One that has
	// ended and not been cleared away yet is not: a signal to it is answered
	// as if it had been delivered, whoever sends it and whatever sandbox
	// either is in, so without this every such process on the machine would
	// be counted as stopped.
	alive  func(pid int) bool
	list   func(dir string) error
	pause  func()
	settle func()
}

// confined shows that this process is inside a boundary that confines
// signals, or says why it could not. later is for the moment of the sweep,
// when the process outside may have gone.
func (s sweeper) confined(c Confined, later bool) error {
	if c.Outside <= 1 || c.Outside == s.self || c.Outside == s.parent {
		return fmt.Errorf("%w: process %d is not a process outside to try a signal on", ErrNotConfined, c.Outside)
	}
	if !filepath.IsAbs(c.Closed) {
		return fmt.Errorf("%w: %q is not a folder the boundary closes, named by its absolute path", ErrNotConfined, c.Closed)
	}
	switch err := s.kill(c.Outside, 0); {
	case err == nil:
		return fmt.Errorf("%w: process %d, which is outside, can be signalled", ErrNotConfined, c.Outside)
	case later && errors.Is(err, syscall.ESRCH):
	case !errors.Is(err, syscall.EPERM):
		return fmt.Errorf("%w: a signal to process %d failed, but not because a sandbox refused it (%v)", ErrNotConfined, c.Outside, err)
	}
	switch err := s.list(c.Closed); {
	case err == nil:
		return fmt.Errorf("%w: %s, which the boundary closes, can be listed", ErrNotConfined, c.Closed)
	case !errors.Is(err, syscall.EPERM):
		return fmt.Errorf("%w: listing %s failed, but not because a sandbox refused it (%v)", ErrNotConfined, c.Closed, err)
	}
	return nil
}

func (s sweeper) sweep(c Confined, ended bool) (int, error) {
	if err := s.confined(c, true); err != nil {
		return 0, err
	}
	if ended {
		s.settle()
	}
	var stopped []int
	for pass := 0; pass < sweepPasses; pass++ {
		found := false
		s.each(func(pid int) {
			// Never this process, the one that started it, the launcher, or
			// process 1; never one stopped in an earlier pass; and never one
			// that has already ended.
			if pid <= 1 || pid == s.self || pid == s.parent || pid == c.Outside || slices.Contains(stopped, pid) || !s.alive(pid) {
				return
			}
			if s.kill(pid, syscall.SIGKILL) == nil {
				stopped, found = append(stopped, pid), true
			}
		})
		if !found {
			return len(stopped), nil
		}
		s.pause()
	}
	return len(stopped), fmt.Errorf("processes kept appearing inside the boundary through %d passes; %d were stopped, and more may be running", sweepPasses, len(stopped))
}

// sweepPrefix opens the line a process that swept leaves on its standard
// error, last: the count, then what the count is of, or why nothing was
// stopped.
const sweepPrefix = "saasy-sweep\t"

// What a sweep's count is of. SweepLeft: the program had ended by itself,
// and these are what it left running. SweepStopped: the program had to be
// ended, and it and what it was running are among these.
const (
	SweepLeft    = "left"
	SweepStopped = "stopped"
)

// SweepState is the word for a sweep that went through.
func SweepState(ended bool) string {
	if ended {
		return SweepLeft
	}
	return SweepStopped
}

// SweepLine is the line a sweep leaves: how many processes it stopped, and
// SweepLeft or SweepStopped, or in their place why it could not sweep or
// could not finish. It starts on a line of its own whatever was written
// before it: a program that was ended in the middle of a line leaves that
// line unfinished, and a sweep line joined to it would not be found.
func SweepLine(stopped int, ended bool, err error) string {
	state := SweepState(ended)
	if err != nil {
		state = strings.Join(strings.Fields(err.Error()), " ")
	}
	return fmt.Sprintf("\n%s%d\t%s\n", sweepPrefix, stopped, state)
}

// ReadSweepLine finds the last sweep line in text, the end of what a process
// inside a boundary wrote to its standard error. It returns how many
// processes were stopped and the state, which is SweepLeft, SweepStopped, or
// why the sweep could not look or finish; found is false when there is no
// such line: the process that was to sweep was itself stopped first, or
// never ran.
//
// The line is the session's word, as everything written from inside is: a
// program in the session can write one like it. After a sweep nothing inside
// is left to write another, so the last one is the sweep's own; a session
// that stopped the sweep and wrote its own line has hidden a count, and
// gained nothing the boundary does not already hold.
func ReadSweepLine(text string) (stopped int, state string, found bool) {
	i := strings.LastIndex("\n"+text, "\n"+sweepPrefix)
	if i < 0 {
		return 0, "", false
	}
	line, _, _ := strings.Cut(text[i+len(sweepPrefix):], "\n")
	count, state, ok := strings.Cut(line, "\t")
	n, err := strconv.Atoi(count)
	if !ok || err != nil || n < 0 || state == "" {
		return 0, "", false
	}
	return n, state, true
}

// WithoutSweepLines is text with the sweep's own lines taken out, for showing
// what a program itself wrote last.
func WithoutSweepLines(text string) string {
	lines := strings.Split(text, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if !strings.HasPrefix(line, sweepPrefix) {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// StopGroup ends what is left of a process group a launcher made, once the
// program it started there is gone. A process inside the boundary may still
// be sweeping (Proof.Sweep) when the launcher's own child has ended, so the
// group is given until the deadline to empty by itself, and is killed then.
// A group that is already empty returns at once.
func StopGroup(pgid int, deadline time.Time) {
	if pgid <= 1 {
		return
	}
	for time.Now().Before(deadline) {
		if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}
