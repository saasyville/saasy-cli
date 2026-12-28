package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The codes of a run refused for what frees by itself (BusyExit).
const (
	// CodeRepositoryBusy is of a repository that another run, or a
	// publication, is on.
	CodeRepositoryBusy cli.ErrorCode = "repository-busy"
	// CodeAccountLoginChanging is of a Builder's account that is being signed
	// in or removed.
	CodeAccountLoginChanging cli.ErrorCode = "account-login-changing"
)

// acquireLock takes the Builder's run lock on this machine, or refuses when
// another run of that Builder holds it. One run of a Builder goes at a time:
// a run removes the clones of the runs before it and moves refs in the
// daemon's checkout, and a second run doing the same under the first would
// take its clone away mid-session.
//
// The lock is held on the open file, not by the file being there: the
// operating system drops it when the process ends, however it ends, so a run
// that was killed leaves nothing to clear by hand. What the file holds is the
// refusal's message, and the line a daemon started after one that was killed
// reads to find the run going (LockLine, ProbeLock). A daemon's
// probe holds a free lock for an instant, so a run that finds the lock held
// tries again after a short wait, lockTries times in all, before it is
// refused. A line that cannot be written refuses the run: the line left
// there would have a daemon take the run for another's.
func acquireLock(p config.Paths, project, builder, runID string) (release func(), err error) {
	tries := 0
	f, who, err := takeLock(p.BuilderLock(project, builder), "the run lock of builder "+builder, runID, func(string) bool {
		if tries++; tries == lockTries {
			return false
		}
		lockWait()
		return true
	})
	switch {
	case errors.Is(err, syscall.EWOULDBLOCK):
		return nil, fmt.Errorf("a run of builder %s is going on this machine (%s); one run of a builder goes at a time, since each removes the clones of the runs before it. Nothing was claimed", builder, who)
	case err != nil:
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

// acquireCheckoutLock takes the lock of the daemon's checkout of repository
// repo on this machine, held while a run moves the checkout:
// the base fetched and mirrored onto its branch, a round's branch fetched,
// the prefetch in its work tree, and the branch made and the clone
// provisioned, or a gate-again's fetch of a commit it verifies again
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

// realRunOn refuses a run of t while a ticket of any Builder on its
// repository (one key, vcs.RepoKey), its own Builder's other tickets among
// them, is claimed, in progress, or verifying in the records, on any machine
// as the records were last brought here, naming that ticket and its Builder:
// one real run goes on a repository at a time while the daemon does not
// update branches, whoever starts it, a run by hand and a gate judged again
// among them. The run's own ticket alone is passed over. The daemon's pick
// skips such a repository already (dispatch); a
// run asks before its setup, again before its claim, by which time a run that
// took the checkout's lock before it has claimed, and once more under the
// records lock in the claim itself (ticket.Service.Alone). Its refusal is a
// RepositoryBusyError. A shadow run skips it: it runs beside the real run by
// design.
func realRunOn(svc *ticket.Service, ch *charter.Charter, t *ticket.Ticket) error {
	for _, name := range ch.Builders.OnRepository(t.To) {
		entries, err := svc.Index.List(ticket.Filter{Project: svc.Project, To: name, Type: ticket.TypeTask})
		if err != nil {
			return fmt.Errorf("reading the tickets of builder %s, on the repository builder %s shares: %w", name, t.To, err)
		}
		for _, e := range entries {
			switch s := e.Ticket.Status; s {
			case ticket.StatusClaimed, ticket.StatusInProgress, ticket.StatusVerifying:
				if e.Ticket.ID == t.ID {
					continue
				}
				on := "the repository builder " + t.To + " shares with it"
				if name == t.To {
					on = "its own repository"
				}
				return &RepositoryBusyError{cli.WithHint("", fmt.Errorf("ticket %s of builder %s is %s, a real run on %s (%s): one real run goes on a repository at a time, since each starts from its base branch and a second would race the first for it. Nothing was claimed", e.Ticket.ID, name, s, on, vcs.RepoKey(ch.Builders[t.To].Remote)),
					"; ", "start ticket "+t.ID+" again once that run has ended")}
			}
		}
	}
	return nil
}

// RepositoryBusyError is a run refused before its claim because another run
// is on its repository: a real run in the records (realRunOn), or a run on
// this machine holding the checkout's lock past the wait
// (acquireCheckoutLock). The daemon holds no ticket for it, and picks it again
// once the repository frees: the command exits BusyExit.
type RepositoryBusyError struct{ Err error }

func (e *RepositoryBusyError) Error() string { return e.Err.Error() }
func (e *RepositoryBusyError) Unwrap() error { return e.Err }

func (e *RepositoryBusyError) Values() cli.ErrorValues {
	return cli.ValuesUnder(CodeRepositoryBusy, e.Err)
}

// BusyExit is the status `saasy run` exits with when it is refused for a
// RepositoryBusyError, EX_TEMPFAIL's.
const BusyExit = 75

// checkoutWait is how long a run waits for its repository's checkout lock,
// and checkoutPoll how often it tries it meanwhile: a setup it waits behind
// fetches the base and prefetches the dependencies, minutes on a cold cache.
// Tests shorten them.
var (
	checkoutWait = 15 * time.Minute
	checkoutPoll = 250 * time.Millisecond
)

// takeLock takes the lock at path, what for a refusal's words, made with its
// folder where it is not there and never through a link, since its file is
// written to; tried at once and then again for as long as again, handed what
// the holder's line says, says so, again doing whatever waiting it does.
// Taken, the lock's line is runID's (LockLine), and f holds it until closed;
// held by another past again, the error is syscall.EWOULDBLOCK and who what
// the holder's line says. A line that cannot be written refuses the run: the
// line left there would have a daemon take the run for another's.
func takeLock(path, what, runID string, again func(who string) bool) (f *os.File, who string, err error) {
	return takeLockLine(path, what, func() string { return LockLine(runID, os.Getpid(), time.Now()) }, runUnwritten, again)
}

// runUnwritten is what a run's lock whose line cannot be written refuses it
// with.
const runUnwritten = "The line in it would not be this run's, and a daemon would take the run for another's, so the run is refused. Nothing was claimed"

// takeLockLine is takeLock writing the line line makes once the lock is
// taken, in the place of a run's, a line that cannot be written refusing its
// taker with unwritten.
func takeLockLine(path, what string, line func() string, unwritten string, again func(who string) bool) (f *os.File, who string, err error) {
	if f, who, err = takeLockFile(path, what, again); err != nil {
		return nil, who, err
	}
	if err := writeLock(f, line()); err != nil {
		f.Close()
		return nil, "", fmt.Errorf("writing %s: %w. %s", what, err, unwritten)
	}
	return f, "", nil
}

// takeLockFile is takeLockLine with nothing written: the lock's line stays the
// last holder's.
func takeLockFile(path, what string, again func(who string) bool) (f *os.File, who string, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, "", fmt.Errorf("making the folder of %s: %w", what, err)
	}
	if f, err = os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600); err != nil {
		return nil, "", fmt.Errorf("opening %s: %w", what, err)
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			break
		}
		if who = holder(f); !again(who) {
			break
		}
	}
	if err != nil {
		defer f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, who, err
		}
		return nil, "", fmt.Errorf("taking %s: %w", what, err)
	}
	return f, "", nil
}

// holder is what the line of a lock another holds says of its holder, read
// from its start whatever was read of f before.
func holder(f *os.File) string {
	raw := make([]byte, lockLineMax)
	n, _ := f.ReadAt(raw, 0)
	if who := strings.TrimSpace(printable(string(raw[:n]))); who != "" {
		return who
	}
	return "it has not said which yet"
}

// lockTries is how many times a run tries its Builder's lock, lockWait apart.
const lockTries = 3

// lockPause is the wait between two tries of a run lock: an instant of a
// probe's, many times over. lockWait waits it; tests replace lockWait.
const lockPause = 100 * time.Millisecond

var lockWait = func() { time.Sleep(lockPause) }

// writeLock writes line into the run lock f, in the place of what was there.
// Tests replace it.
var writeLock = func(f *os.File, line string) error {
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err := f.WriteAt([]byte(line), 0)
	return err
}

// lockLineMax bounds what is read of a run lock's line.
const lockLineMax = 512

// LockLine is the line a run writes into its Builder's lock once it holds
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

// ProbeLock reports whether the run lock at path is held, and when it is,
// the line its holder wrote (LockLine), which may be empty or another run's
// for the moment between a run's taking of the lock and its writing of it. A
// lock file that is not there is a lock nobody holds.
//
// The probe opens the file for itself, tries the lock without waiting, and
// closes the file, for a daemon's recovery after a restart. A flock belongs
// to the open file description, so the close lets go of what the probe took
// and of nothing else: a
// free lock is held by the probe for that moment, and a run of the Builder
// that tries it in that moment tries again after a wait (acquireLock).
func ProbeLock(path string) (held bool, line string, err error) {
	// No link followed, and no wait on something that is not a file.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("opening the run lock %s: %w", path, err)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return false, "", fmt.Errorf("the run lock %s is not a plain file", path)
	}
	switch err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); {
	case err == nil:
		return false, "", nil
	case !errors.Is(err, syscall.EWOULDBLOCK):
		return false, "", fmt.Errorf("probing the run lock %s: %w", path, err)
	}
	raw := make([]byte, lockLineMax)
	n, err := f.ReadAt(raw, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return true, "", fmt.Errorf("reading the run lock %s: %w", path, err)
	}
	return true, string(raw[:n]), nil
}
