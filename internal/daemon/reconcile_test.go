package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// fakeProcs is a process table a test writes.
type fakeProcs map[int]procFacts

func (f fakeProcs) facts(pid int) (procFacts, error) {
	if pid == 666 {
		return procFacts{}, errors.New("the table could not be read")
	}
	p, ok := f[pid]
	if !ok {
		return procFacts{}, errNoProcess
	}
	return p, nil
}

// Rule 1 of the reconcile: an adopted child is labelled a gate-again by a mark
// that is a gate-again's alone, its record at verifying with a commit verified
// and no session, naming the run it continues; a round's record names the run
// it continues too, at its claim, in its session, and at verifying once its
// session ran, and so does the cap's write, and none of them is labelled one;
// nor is a first run's.
func TestAnAdoptedRunIsAGateAgainByItsOwnMark(t *testing.T) {
	commit, before := strings.Repeat("a", 40), "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12"
	for _, c := range []struct {
		name string
		rec  ticket.RunRecord
		want bool
	}{
		{"a gate-again's", ticket.RunRecord{Status: ticket.StatusVerifying, Continues: before, VerifiedCommit: commit, Round: 2, ContinuedCommit: commit}, true},
		{"a round's at its claim", ticket.RunRecord{Status: ticket.StatusClaimed, Continues: before, Round: 2, ContinuedCommit: commit}, false},
		{"a round's in its session", ticket.RunRecord{Status: ticket.StatusInProgress, Continues: before, Round: 2, ContinuedCommit: commit}, false},
		{"a round's at verifying", ticket.RunRecord{Status: ticket.StatusVerifying, Continues: before, Round: 2, ContinuedCommit: commit, VerifiedCommit: commit, SessionEnd: ticket.SessionSuccess}, false},
		{"the cap's", ticket.RunRecord{Status: ticket.StatusBlocked, Continues: before, Round: 1, ContinuedCommit: commit}, false},
		{"a first run's at verifying", ticket.RunRecord{Status: ticket.StatusVerifying, VerifiedCommit: commit, SessionEnd: ticket.SessionSuccess}, false},
	} {
		if got := gateAgainRecord(&c.rec); got != c.want {
			t.Errorf("%s: labelled a gate-again %v", c.name, got)
		}
	}
}

// An adopted child's label under rule 1 of the reconcile: the label is the
// one adopt gives the child it takes up, from the run's record, and not
// gateAgainRecord's answer alone: a gate-again's record adopted is a
// gate-again's child, a round's at verifying is not.
func TestAdoptLabelsAGateAgainsChildByItsRecord(t *testing.T) {
	commit, before := strings.Repeat("a", 40), "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12"
	for i, c := range []struct {
		name string
		rec  ticket.RunRecord
		want string
	}{
		{"a gate-again's", ticket.RunRecord{Status: ticket.StatusVerifying, Continues: before, VerifiedCommit: commit}, "gate_again=true"},
		{"a round's at verifying", ticket.RunRecord{Status: ticket.StatusVerifying, Continues: before, Round: 2, ContinuedCommit: commit, VerifiedCommit: commit, SessionEnd: ticket.SessionSuccess}, "gate_again=false"},
	} {
		p, svc := recordsWithoutGit(t)
		s, _, logged := daemonOver(t, p, svc)
		// No process in the table: the adopted child is found gone at its first
		// probe, and its end, with no record kept here, is said and judged
		// nothing of.
		s.procs = fakeProcs{}
		rec := c.rec
		rec.RunID, rec.Ticket, rec.Builder, rec.StartedAt = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e3"+string(rune('0'+i)), "ex-3f9a1c2", "b", time.Now()
		s.adopt(run.RunLock{Builder: "b", RunID: rec.RunID, Path: p.RunLock("p", "b", rec.RunID)}, run.LockHolder{RunID: rec.RunID, PID: 4242, Since: rec.StartedAt}, rec.StartedAt, &rec)
		await(t, logged, "the adopted child's end", func() bool {
			return s.children.Count() == 0 && strings.Contains(logged.String(), "adopted run ended")
		})
		// The line adopt says of the child it took up, from the child's label.
		var adopted string
		for _, line := range strings.Split(logged.String(), "\n") {
			if strings.Contains(line, `msg="run adopted`) {
				adopted = line
			}
		}
		if !strings.Contains(adopted, "run="+rec.RunID) || !strings.Contains(adopted, c.want) {
			t.Errorf("%s: adopted as %q:\n%s", c.name, adopted, logged.String())
		}
	}
}

// After a daemon's restart, the process a run lock's line names is
// confirmed as the run's by the kernel's facts alone: alive, of this user,
// the leader of its own group, and started no later than the lock was
// taken, with a few seconds' slack for two wall clocks.
func TestALocksProcessIsConfirmedByTheKernelsFacts(t *testing.T) {
	since := time.Date(2026, 10, 11, 9, 30, 0, 0, time.UTC)
	me := os.Getuid()
	proc := func(pid int, change func(p *procFacts)) procFacts {
		p := procFacts{PID: pid, PPID: 1, PGID: pid, RUID: me, EUID: me, Started: since.Add(-time.Minute)}
		if change != nil {
			change(&p)
		}
		return p
	}
	procs := fakeProcs{
		100: proc(100, nil),
		101: proc(101, func(p *procFacts) { p.Started = since.Add(startSlack) }),
		102: proc(102, func(p *procFacts) { p.Started = since.Add(startSlack + time.Microsecond) }),
		103: proc(103, func(p *procFacts) { p.PGID = 99 }),
		104: proc(104, func(p *procFacts) { p.RUID = me + 1 }),
		105: proc(105, func(p *procFacts) { p.EUID = me + 1 }),
		106: proc(106, func(p *procFacts) { p.Zombie = true }),
	}
	s := &server{procs: procs}
	for _, c := range []struct {
		pid  int
		want string
	}{
		{100, ""},
		{101, ""},
		{102, "after the lock was taken"},
		{103, "does not lead its own process group (its group is 99)"},
		{104, "not this user's"},
		{105, "not this user's"},
		{106, "has ended"},
		{107, "is gone"},
		{666, "could not be read"},
	} {
		started, why := s.confirm(run.LockHolder{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12", PID: c.pid, Since: since})
		switch {
		case c.want == "" && (why != "" || !started.Equal(procs[c.pid].Started)):
			t.Errorf("process %d: not confirmed (%s), started %s", c.pid, why, started)
		case c.want != "" && (!strings.Contains(why, c.want) || !started.IsZero()):
			t.Errorf("process %d: %q, want %q", c.pid, why, c.want)
		}
	}
}

// A locks folder that cannot be listed is said by the start's reconcile, and
// by no tick before or after it, whose look again at the run locks says
// nothing of it.
func TestAnUnlistableLocksFolderIsSaidByTheStartAlone(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lists a folder whatever its mode")
	}
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	locks := p.Locks("p")
	if err := os.MkdirAll(locks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locks, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locks, 0o755) })
	if _, err := os.ReadDir(locks); err == nil {
		t.Skip("this system lists a folder at mode 000")
	}
	for range 3 {
		s.recheckLocks()
	}
	if log := logged.String(); log != "" {
		t.Errorf("a tick's look at the run locks said:\n%s", log)
	}
	s.reconcile(t.Context())
	for range 3 {
		s.recheckLocks()
	}
	if n := strings.Count(logged.String(), "the run locks could not be listed"); n != 1 {
		t.Errorf("the unlistable locks folder was said %d times, want once by the start:\n%s", n, logged.String())
	}
}

// takeRunLock takes under p the own lock of the run that line names, in the
// test's own process, as the run takes it, with line in it, and lets go of it
// when the test ends.
func takeRunLock(t *testing.T, p config.Paths, builder, line string) *os.File {
	t.Helper()
	h, err := run.ParseLockLine(line)
	if err != nil {
		t.Fatal(err)
	}
	return takeLockAt(t, p.RunLock("p", builder, h.RunID), line)
}

// takeLockAt is takeRunLock for the lock at path, whatever run line names.
func takeLockAt(t *testing.T, path, line string) *os.File {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte(line), 0); err != nil {
		t.Fatal(err)
	}
	return f
}

// A lock held by a process not confirmed as its run's is said once over the
// ticks that find it so, and again, once, when its line comes to name another
// process, which is another unknown.
func TestAnUnknownLockIsSaidAgainOnceItsLineNamesAnotherProcess(t *testing.T) {
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e60"
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	me := os.Getuid()
	s.procs = fakeProcs{
		100: {PID: 100, PPID: 1, PGID: 99, RUID: me, EUID: me},
		101: {PID: 101, PPID: 1, PGID: 99, RUID: me, EUID: me},
	}
	lock := takeRunLock(t, p, "b", run.LockLine(runID, 100, time.Now()))
	for range 3 {
		s.recheckLocks()
	}
	if err := lock.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if _, err := lock.WriteAt([]byte(run.LockLine(runID, 101, time.Now())), 0); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		s.recheckLocks()
	}
	log := logged.String()
	if countLines(log, "not confirmed as its run's", "builder=b") != 2 || countLines(log, "not confirmed as its run's", "pid=100") != 1 || countLines(log, "not confirmed as its run's", "pid=101") != 1 {
		t.Errorf("the unknown was not said once for each process its line named:\n%s", log)
	}
	if h := s.locks[p.RunLock("p", "b", runID)]; h.kind != lockUnknown || h.pid != 101 {
		t.Errorf("what holds the lock, as kept: %+v", h)
	}
}

// An adopted run's lock is looked at once a second for its end: the first
// look at once, each next a second after the one before. Every gap between
// two looks is a second or more, and the smallest is under a second and a
// half, which a gap a stall drew out leaves standing. The first look is held
// with the interval made an hour: the child whose lock is free then ends at
// once.
func TestAnAdoptedRunIsLookedAtOnceASecond(t *testing.T) {
	if adoptedPoll != time.Second {
		t.Errorf("an adopted run is looked at every %s, want every second", adoptedPoll)
	}
	cs := NewChildren()
	var mu sync.Mutex
	var looks []time.Time
	freed := func() bool {
		mu.Lock()
		defer mu.Unlock()
		looks = append(looks, time.Now())
		return len(looks) == 4
	}
	c := &child{Ticket: "ex-3f9a1c2", Builder: "b"}
	cs.adopt(c, freed, func(*child) {})
	select {
	case <-c.ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the adopted child was not found ended at its fourth look")
	}
	mu.Lock()
	smallest := time.Duration(-1)
	for i := 1; i < len(looks); i++ {
		gap := looks[i].Sub(looks[i-1])
		if gap < time.Second {
			t.Errorf("look %d came %s after the one before, under a second", i+1, gap)
		}
		if smallest < 0 || gap < smallest {
			smallest = gap
		}
	}
	mu.Unlock()
	if smallest >= time.Second+time.Second/2 {
		t.Errorf("the looks came %s apart at the least, want a second", smallest)
	}

	was := adoptedPoll
	adoptedPoll = time.Hour
	t.Cleanup(func() { adoptedPoll = was })
	first := &child{Ticket: "ex-3f9a1c3", Builder: "c"}
	cs.adopt(first, func() bool { return true }, func(*child) {})
	select {
	case <-first.ended:
	case <-time.After(10 * time.Second):
		t.Error("an adopted child whose lock was free was not found ended at once, its first look waiting for the interval")
	}
}

// An adopted run whose record has no limits is held to the default
// run_timeout, two hours: the backstop's stop signal goes to its group two
// hours and five minutes after its start by the daemon's clock, and not a
// second before. Its process is a group of the test's own, which the signal
// does not end.
func TestAnAdoptedRunWithNoLimitsIsHeldToTwoHours(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	pgid, _ := standingGroup(t)
	me, started := os.Getuid(), clk.Now()
	s.procs = fakeProcs{pgid: {PID: pgid, PPID: 1, PGID: pgid, RUID: me, EUID: me, Started: started}}
	rec := &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e61", Ticket: "ex-3f9a1c2", Status: ticket.StatusInProgress, Unattended: true, StartedAt: started, BuilderPart: ticket.BuilderPart{Builder: "b"}}
	lock := p.RunLock("p", "b", rec.RunID)
	s.adopt(run.RunLock{Builder: "b", RunID: rec.RunID, Path: lock}, run.LockHolder{RunID: rec.RunID, PID: pgid, Since: started}, started, rec)
	cs := s.children.all()
	if len(cs) != 1 || cs[0].Bound != 2*time.Hour {
		t.Fatalf("the adopted run: %+v", cs)
	}
	clk.Advance(2*time.Hour + 5*time.Minute - time.Second)
	s.backstop()
	if strings.Contains(logged.String(), "run still going past its bound") {
		t.Fatalf("an adopted run was stopped before two hours and five minutes:\n%s", logged.String())
	}
	clk.Advance(time.Second)
	s.backstop()
	if countLines(logged.String(), "run still going past its bound", "bound=2h0m0s") != 1 {
		t.Errorf("the adopted run was not stopped at two hours and five minutes:\n%s", logged.String())
	}
	// Its end: its lock file there, and free.
	if err := os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cs[0].ended:
	case <-time.After(10 * time.Second):
		t.Fatalf("the adopted run did not end once its lock was free\n%s", logged.String())
	}
}

// A lock's process may start five seconds after the lock's time and still be
// the lock's: one that started five seconds after it is confirmed, and one
// that started five seconds and a microsecond after it is not.
func TestALocksProcessMayStartFiveSecondsAfterItsLock(t *testing.T) {
	since := time.Date(2026, 10, 11, 9, 30, 0, 0, time.UTC)
	me := os.Getuid()
	after := func(pid int, d time.Duration) procFacts {
		return procFacts{PID: pid, PPID: 1, PGID: pid, RUID: me, EUID: me, Started: since.Add(d)}
	}
	s := &server{procs: fakeProcs{100: after(100, 5*time.Second), 101: after(101, 5*time.Second+time.Microsecond)}}
	holder := func(pid int) run.LockHolder {
		return run.LockHolder{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12", PID: pid, Since: since}
	}
	if started, why := s.confirm(holder(100)); why != "" || !started.Equal(since.Add(5*time.Second)) {
		t.Errorf("a process started five seconds after its lock: %q, started %s", why, started)
	}
	if started, why := s.confirm(holder(101)); !strings.Contains(why, "after the lock was taken") || !started.IsZero() {
		t.Errorf("a process started five seconds and a microsecond after its lock: %q, started %s", why, started)
	}
}
