package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
)

// The codes of a run refused for what frees by itself (BusyExit).
const (
	// CodeRepositoryBusy is of a repository whose checkout another run, or a
	// publication, is moving.
	CodeRepositoryBusy cli.ErrorCode = "repository-busy"
	// CodeAccountLoginChanging is of a Builder's account that is being signed
	// in or removed.
	CodeAccountLoginChanging cli.ErrorCode = "account-login-changing"
)

// acquireCheckoutLock takes the lock of the daemon's checkout of repository
// repo on this machine, held while a run moves the checkout:
// the base fetched and mirrored onto its branch, a round's branch fetched,
// the prefetch in its work tree, and the branch made and the clone
// provisioned, or a gate-again's look at clones that another run may remove
// (roundsHeldMore) and its fetch of a commit it verifies again
// (verifiedAgain), so that two runs on one repository, of its several Builders,
// never move it under each other. A run that finds it held waits for it,
// trying again checkoutPoll apart, up to checkoutWait, and is then refused
// before its claim, naming the run that holds it, as the lock's line says;
// the end of ctx ends the wait, and refuses the run too. waiting, where it is
// not nil, is told the holder once, as the wait starts. release is safe to
// call more than once: a run lets go of it once its clone is made, and a
// refusal before that lets go of it all the same.
func acquireCheckoutLock(ctx context.Context, p config.Paths, project, repo, runID string, waiting func(who string)) (release func(), err error) {
	return checkoutLock(ctx, p, project, repo, runID, runTakes, waiting)
}

// lockCheckout is acquireCheckoutLock for the driver's run runID, which says
// whom it waits for.
func (d *Driver) lockCheckout(ctx context.Context, repoName, runID string) (release func(), err error) {
	return acquireCheckoutLock(ctx, d.Paths, d.Project, repoName, runID, func(who string) {
		d.say("run %s: waiting for the daemon's checkout of %s, which another run on this machine is moving (%s)", runID, repoName, who)
	})
}

// checkoutTaker is who takes a checkout's lock: a run, or saasy publish
// (CheckoutLock). the and this name it in a refusal's words, again says how it
// is started again, and unwritten what it is refused with where its line
// cannot be written; line is the line it writes into the lock, which a
// refusal of another taker names it by.
type checkoutTaker struct {
	the, this, again, unwritten string
	line                        func(id string, pid int, since time.Time) string
}

var (
	runTakes     = checkoutTaker{the: "the run", this: "this run", again: "Start the run again", unwritten: runUnwritten, line: LockLine}
	publishTakes = checkoutTaker{the: "saasy publish", this: "saasy publish", again: "Run saasy publish again", unwritten: "The line in it would not name this publication, so nothing more is done. Nothing was published", line: publishLockLine}
)

// publishLockLine is the line saasy publish writes into a checkout's lock it
// holds: its own ID, which names no run, beside its process and since when.
func publishLockLine(id string, pid int, since time.Time) string {
	return fmt.Sprintf("%s %s, process %d, since %s\n", publishHolds, id, pid, since.UTC().Format(time.RFC3339))
}

// publishHolds opens the line of a checkout's lock saasy publish holds.
const publishHolds = "saasy publish"

// checkoutLock is acquireCheckoutLock for taker, its refusals naming who
// waits and who holds the lock by the holder's line.
func checkoutLock(ctx context.Context, p config.Paths, project, repo, id string, taker checkoutTaker, waiting func(who string)) (release func(), err error) {
	start := time.Now()
	line := func() string { return taker.line(id, os.Getpid(), time.Now()) }
	f, who, err := takeLockLine(p.CheckoutLock(project, repo), "the lock of repository "+repo+"'s checkout", line, taker.unwritten, func(who string) bool {
		if ctx.Err() != nil || time.Since(start) >= checkoutWait {
			return false
		}
		if waiting != nil {
			waiting(who)
			waiting = nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(checkoutPoll):
		}
		return true
	})
	holder, done := "another run", "that one has made its clone"
	if strings.HasPrefix(who, publishHolds+" ") {
		holder, done = publishHolds, "it has let go of it"
	}
	switch {
	case errors.Is(err, syscall.EWOULDBLOCK) && ctx.Err() != nil:
		return nil, fmt.Errorf("the daemon's checkout of repository %s is being moved by %s on this machine (%s), and %s stopped while it waited for it: %w", repo, holder, who, taker.the, ctx.Err())
	case errors.Is(err, syscall.EWOULDBLOCK):
		return nil, &RepositoryBusyError{cli.WithHint("", fmt.Errorf("the daemon's checkout of repository %s is being moved by %s on this machine (%s), which held it past the %s %s waits: one at a time moves the checkout's work tree and refs, a run fetching its base, prefetching, and making its clone there, and saasy publish bringing it up to its base and reading a merge from it", repo, holder, who, checkoutWait, taker.this),
			". ", taker.again+" once "+done)}
	case err != nil:
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(func() { _ = f.Close() }) }, nil
}

// CheckoutLock is the lock of the daemon's checkout of repository repo, taken
// as a run takes it (acquireCheckoutLock), for a command that moves the
// checkout outside a run: `saasy publish`, which brings it up to its base
// branch and reads a merge from it. id names the command in the lock's line,
// which says it is saasy publish's (publishLockLine), so that a run or
// another publication it keeps waiting names it so, and never as a run.
func CheckoutLock(ctx context.Context, p config.Paths, project, repo, id string, waiting func(who string)) (release func(), err error) {
	return checkoutLock(ctx, p, project, repo, id, publishTakes, waiting)
}

// NewRunID is a fresh ID of a run's shape, a lowercase UUID.
func NewRunID() (string, error) { return newRunID() }

// RepositoryBusyError is a run refused before its claim because another run,
// or a publication, holds the lock of its repository's checkout on this
// machine past the wait (acquireCheckoutLock). The daemon holds no ticket for
// it, and picks it again: the command exits BusyExit.
type RepositoryBusyError struct{ Err error }

func (e *RepositoryBusyError) Error() string { return e.Err.Error() }
func (e *RepositoryBusyError) Unwrap() error { return e.Err }

func (e *RepositoryBusyError) Values() cli.ErrorValues {
	return cli.ValuesUnder(CodeRepositoryBusy, e.Err)
}

// BusyExit is the status `saasy run` exits with when it is refused for what
// frees with no change of its ticket (refusal), EX_TEMPFAIL's.
const BusyExit = 75

// checkoutWait is how long a run waits for its repository's checkout lock,
// and checkoutPoll how often it tries it meanwhile: a setup it waits behind
// fetches the base and prefetches the dependencies, minutes on a cold cache.
// Tests shorten them.
var (
	checkoutWait = 15 * time.Minute
	checkoutPoll = 250 * time.Millisecond
)

// runUnwritten is what a run's lock whose line cannot be written refuses it
// with.
const runUnwritten = "The line in it would not be this run's, and a daemon would take the run for another's, so the run is refused. Nothing was claimed"

// lockWait is the wait between two tries of a run's lock (locks.FewTries), and
// writeLock writes a lock's line. Tests replace each.
var (
	lockWait  = locks.Wait
	writeLock = locks.Write
)

// takeLockLine is locks.Take, with the lock's line the one that line makes. A
// line that cannot be written refuses the taker with unwritten, since the one
// left there would name another.
func takeLockLine(path, what string, line func() string, unwritten string, again func(who string) bool) (f *os.File, who string, err error) {
	if f, who, err = locks.Take(path, what, again); err != nil {
		return nil, who, err
	}
	if err := writeLine(f, what, line(), unwritten); err != nil {
		f.Close()
		return nil, "", err
	}
	return f, "", nil
}

func writeLine(f *os.File, what, line, unwritten string) error {
	if err := writeLock(f, line); err != nil {
		return fmt.Errorf("writing %s: %w. %s", what, err, unwritten)
	}
	return nil
}

// LockLine is the line a run writes into each of its locks once it holds
// it: the run, its process, and since when by this machine's clock, in whole
// seconds.
func LockLine(runID string, pid int, since time.Time) string {
	return fmt.Sprintf("run %s, process %d, since %s\n", runID, pid, since.UTC().Format(time.RFC3339))
}

// LockHolder is what a held run lock's line says of the run that holds it.
type LockHolder struct {
	RunID string
	PID   int
	Since time.Time
}

var lockLineRe = regexp.MustCompile(`^run (\S+), process ([0-9]{1,10}), since (\S+)\n?$`)

// ParseLockLine reads a run lock's line (LockLine). The line is the run's
// word, read by a daemon that has yet to confirm the process it names: one
// that is not the line a run writes, names no run, or names process 0 or 1,
// is refused.
func ParseLockLine(line string) (LockHolder, error) {
	m := lockLineRe.FindStringSubmatch(line)
	if m == nil {
		return LockHolder{}, fmt.Errorf("its line %q is not the line a run writes", clipRunes(printable(line), 120, "..."))
	}
	if !runIDRe.MatchString(m[1]) {
		return LockHolder{}, fmt.Errorf("its line names %q, which is not a run's ID", clipRunes(printable(m[1]), 60, "..."))
	}
	pid, err := strconv.Atoi(m[2])
	if err != nil || pid <= 1 {
		return LockHolder{}, fmt.Errorf("its line names process %s, which no run is", m[2])
	}
	since, err := time.Parse(time.RFC3339, m[3])
	if err != nil {
		return LockHolder{}, fmt.Errorf("its line's time %q does not read: %w", clipRunes(printable(m[3]), 60, "..."), err)
	}
	return LockHolder{RunID: m[1], PID: pid, Since: since.UTC()}, nil
}
