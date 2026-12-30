//go:build integration

package daemon

import (
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// leftRun is the run a daemon before the one under test left going.
const leftRun = "33333333-4444-4555-8666-777777777777"

// liveRun is a stand-in for a run a daemon before this one started and left
// going when it was killed: a process in a group of its own, holding its
// own run lock with the line a run writes. The test takes the lock,
// hands it to the stand-in as its descriptor 3, and lets go of its own, so
// that the stand-in's end frees it as a run's does; what the stand-in starts
// does not get it, as a run's close-on-exec keeps it from a run's. It starts
// a session in a group of its own, which writes its group where the launcher
// writes it and its number to record/session (sessionPerl), carrying
// --session-id and the run as the sandbox runtime's process does,
// notes each stop signal in record/term and ends on it (with hang, goes on),
// and ends by itself once record/end is there. Until Linux has a process
// table reader, a test that waits for the kernel's process table to confirm
// the run's group passes only on macOS.
type liveRun struct {
	pid, session int
	record       string
	done         chan struct{}
}

func startLiveRun(t *testing.T, p config.Paths, builder, runID string, hang bool) *liveRun {
	t.Helper()
	return startLiveRunOn(t, p, p.RunLock("p", builder, runID), runID, hang)
}

// startLiveRunOn is startLiveRun holding the lock at path.
func startLiveRunOn(t *testing.T, p config.Paths, path, runID string, hang bool) *liveRun {
	t.Helper()
	lock := holdLockAt(t, path)
	runDir := p.Run(runID)
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	onTerm := `echo term >> "$1/term"; exit 1`
	if hang {
		onTerm = `echo term >> "$1/term"`
	}
	script := `trap '` + onTerm + `' TERM
perl -e '` + sessionPerl + `' -- "$2/` + runner.GroupFile + `" "$1/session" -- --session-id "$3" 3>&- &
while [ ! -f "$1/end" ]; do sleep 0.05 3>&-; done
`
	l := &liveRun{record: t.TempDir(), done: make(chan struct{})}
	cmd := exec.Command("/bin/sh", "-c", script, "run", l.record, runDir, runID)
	cmd.ExtraFiles = []*os.File{lock}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	l.pid = cmd.Process.Pid
	go func() { _ = cmd.Wait(); close(l.done) }()
	t.Cleanup(func() {
		_ = syscall.Kill(-l.pid, syscall.SIGKILL)
		if l.session > 1 {
			_ = syscall.Kill(-l.session, syscall.SIGKILL)
		}
		<-l.done
	})
	writeLockLine(t, lock, run.LockLine(runID, l.pid, time.Now()))
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); l.session <= 1; time.Sleep(20 * time.Millisecond) {
		raw, _ := os.ReadFile(filepath.Join(l.record, "session"))
		l.session, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		if time.Now().After(deadline) {
			t.Fatal("the stand-in's session did not start")
		}
	}
	return l
}

// termed reports whether the stand-in was sent the stop signal.
func (l *liveRun) termed() bool {
	_, err := os.Lstat(filepath.Join(l.record, "term"))
	return err == nil
}

// end has the stand-in end by itself, as a run that recorded its end does.
func (l *liveRun) end(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(l.record, "end"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (l *liveRun) ended() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

// holdLock takes the own lock of the Builder's run runID as the run does, in
// the test's own process, and lets go of it when the test ends.
func holdLock(t *testing.T, p config.Paths, builder, runID string) *os.File {
	t.Helper()
	return holdLockAt(t, p.RunLock("p", builder, runID))
}

func holdLockAt(t *testing.T, path string) *os.File {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func writeLockLine(t *testing.T, lock *os.File, line string) {
	t.Helper()
	if err := lock.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if _, err := lock.WriteAt([]byte(line), 0); err != nil {
		t.Fatal(err)
	}
}

// plantRecord writes this machine's copy of a run's record of tk in its
// directory, as a run the daemon started has it from its claim on:
// unattended, at in_progress, bound to ten minutes from started; change
// changes it first.
func plantRecord(t *testing.T, p config.Paths, tk *ticket.Ticket, runID string, started time.Time, change func(*ticket.RunRecord)) *ticket.RunRecord {
	t.Helper()
	limits := config.Limits{Timeout: config.Duration(time.Minute), CheckTimeout: config.Duration(time.Minute), RunTimeout: config.Duration(10 * time.Minute)}.WithDefaults()
	rec := &ticket.RunRecord{
		RunID: runID, SchemaVersion: ticket.SchemaVersion, Project: "p", Ticket: tk.ID, BuilderPart: ticket.BuilderPart{Builder: tk.To, Gate: []ticket.GateResult{}}, RunEntry: claude, Attempt: ticket.AttemptFirst,
		Status: ticket.StatusInProgress, Unattended: true, StartedAt: started, Limits: &limits, Machine: "host-a",
	}
	if change != nil {
		change(rec)
	}
	keepRecord(t, p, rec)
	return rec
}

// claimed writes, from the Chief's clone, the claim of run runID, one of this
// machine's, in the records: its ticket holds its repository's lane.
func (d *dispatcher) claimed(tk *ticket.Ticket, runID string) {
	d.t.Helper()
	rec := &ticket.RunRecord{RunID: runID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: d.clock.Now(), Machine: "host-a",
		BuilderPart: ticket.BuilderPart{Builder: tk.To, Gate: []ticket.GateResult{}}}
	if _, err := d.mayor.As(config.ActorSaasy, runID).Transition(d.t.Context(), tk.ID, []string{ticket.StatusReady}, ticket.StatusClaimed, "", rec); err != nil {
		d.t.Fatal(err)
	}
}

// said counts the lines of the log that hold every one of parts.
func said(log string, parts ...string) int {
	n := 0
	for _, line := range strings.Split(log, "\n") {
		all := true
		for _, part := range parts {
			all = all && strings.Contains(line, part)
		}
		if all {
			n++
		}
	}
	return n
}

// Rule 1 of the reconcile, the live runs: a daemon started over a run a
// daemon before it left going, whose process it confirms and whose record
// says a daemon started it, adopts it: a child with its process, its ticket,
// its Builder, its record's start and bound, and no pipes, counted for the
// cap and as a holder of its repository's lane. A stop sends it the stop signal by its
// group and waits for its end, which its lock freeing tells, before the
// lease goes.
func TestADaemonStartedOverALiveRunAdoptsItAndStopsIt(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c"}, 1)
	tb := d.file("b", "left going", false, ticket.PriorityNormal)
	next := d.file("b", "b's next", false, ticket.PriorityHigh)
	tc := d.file("c", "c's", false, ticket.PriorityHigh)
	d.mode(next.ID, "claim")
	d.mode(tc.ID, "claim")
	rec := plantRecord(t, d.p, tb, leftRun, d.clock.Now(), nil)
	l := startLiveRun(t, d.p, "b", leftRun, false)
	d.start()

	cs := d.server.children.all()
	if len(cs) != 1 {
		t.Fatalf("%d children after the start, want the run adopted\n%s", len(cs), d.logged.String())
	}
	c := cs[0]
	if c.adopted == nil || c.PID != l.pid || c.Ticket != tb.ID || c.Builder != "b" || c.RunID() != leftRun || !c.Started.Equal(rec.StartedAt) || c.Bound != 10*time.Minute || c.exitCode() != "unknown" {
		t.Errorf("the child adopted: %+v", c)
	}
	if said(d.logged.String(), "run adopted", "ticket="+tb.ID, "run="+leftRun, "pid="+strconv.Itoa(l.pid), "bound=10m0s") != 1 {
		t.Errorf("the adoption was not said once:\n%s", d.logged.String())
	}
	// Counted: the cap of one is full, and so is the lane of b's repository.
	d.tick()
	if d.started(next.ID) || d.started(tc.ID) {
		t.Fatalf("a run was started beside the adopted one: b's next %v, c's %v", d.started(next.ID), d.started(tc.ID))
	}
	if l.termed() || l.ended() {
		t.Fatal("the adopted run was stopped while the daemon served")
	}

	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
	if !l.termed() || !l.ended() {
		t.Errorf("the stop: the stand-in was signalled %v, has ended %v", l.termed(), l.ended())
	}
	log := d.logged.String()
	if idx := strings.Index(log, "adopted run ended"); idx < 0 || !strings.Contains(log[idx:], "every run has ended") || !strings.Contains(log[idx:], "lease released") {
		t.Errorf("the lease went before the adopted run's end was handled:\n%s", log)
	}
	if look := run.LookAtLock(d.p.RunLock("p", "b", leftRun)); look.State != locks.Free {
		t.Errorf("the run lock after the stop: %+v", look)
	}
}

// Rule 1 and the run's bound: an adopted run is held to its bound from its
// record's started_at and limits, by the daemon's clock, as a child it started
// is: the stop signal to its group five minutes past it, and the kill with its
// session's group (session.pgid) the stop bound after that; its failure is
// then recorded and judged, killed before a commit was verified: returned to
// ready, retry 1.
func TestAnAdoptedRunIsHeldToItsBound(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "past its bound", false, ticket.PriorityNormal)
	rec := plantRecord(t, d.p, tb, leftRun, d.clock.Now(), nil)
	l := startLiveRun(t, d.p, "b", leftRun, true)
	d.start()
	d.await("the adoption", func() bool { return d.server.children.Running(tb.ID) })
	// What the run wrote in the records before the daemon was killed.
	own := d.server.svc.As(config.ActorSaasy, leftRun)
	for _, step := range [][2]string{{ticket.StatusReady, ticket.StatusClaimed}, {ticket.StatusClaimed, ticket.StatusInProgress}} {
		if _, err := own.Transition(t.Context(), tb.ID, []string{step[0]}, step[1], "", rec); err != nil {
			t.Fatal(err)
		}
	}

	d.clock.Advance(10*time.Minute + backstopGrace - time.Second)
	d.tick()
	if l.termed() {
		t.Fatal("an adopted run within its bound and the grace was stopped")
	}
	d.clock.Advance(time.Second)
	d.tick()
	d.await("the stop signal to the adopted run's group", l.termed)
	if l.ended() || !strings.Contains(d.logged.String(), "run still going past its bound") {
		t.Fatalf("past its bound:\n%s", d.logged.String())
	}
	d.clock.Advance(childStopBound)
	d.tick()
	d.await("the adopted run to be killed", l.ended)
	d.await("its session to be killed", func() bool { return errors.Is(syscall.Kill(l.session, 0), syscall.ESRCH) })
	// The tick that killed it goes on to its pick, which may find the ticket
	// returned already and start it: the fake refuses it, which writes
	// nothing.
	d.await("its end to be judged", func() bool { return strings.Contains(d.logged.String(), "returned to ready") })
	if !strings.Contains(d.logged.String(), "run killed past its bound; its ticket is failed") {
		t.Errorf("the kill's end:\n%s", d.logged.String())
	}
	for _, c := range d.server.children.all() {
		if c.adopted != nil {
			t.Error("the adopted run is still in the set after its end was handled")
		}
	}
	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Fatalf("the ticket: %+v, %v", got, err)
	}
	if ran, err := d.server.svc.Store.ReadRun(leftRun); err != nil || ran.Failure == nil || ran.Failure.Stage != run.StageRun || !strings.Contains(ran.Failure.Reason, "time limit of 10m0s") || !ran.Unattended {
		t.Errorf("the run's record: %+v, %v", ran, err)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Rule 1: an adopted run that ends by itself frees its lock, and its end is
// handled as a child's: judged from this machine's copy of its record, here
// failed at run with no verified commit, so returned to ready with retry 1;
// it holds its lane still, and the next tick picks the ticket.
func TestAnAdoptedRunThatEndsByItselfIsJudged(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "ends by itself", false, ticket.PriorityNormal)
	d.mode(tb.ID, "claim")
	const reason = "the run's process is gone"
	rec := plantRecord(t, d.p, tb, leftRun, d.clock.Now(), func(r *ticket.RunRecord) {
		r.Status, r.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: run.StageRun, Reason: reason}
	})
	l := startLiveRun(t, d.p, "b", leftRun, false)
	d.start()
	d.await("the adoption", func() bool { return d.server.children.Running(tb.ID) })
	// What the run wrote in the records: its moves, and its failure.
	own := d.server.svc.As(config.ActorSaasy, leftRun)
	going := *rec
	going.Failure = nil
	steps := []struct {
		from, to, comment string
		rec               *ticket.RunRecord
	}{
		{ticket.StatusReady, ticket.StatusClaimed, "", &going},
		{ticket.StatusClaimed, ticket.StatusInProgress, "", &going},
		{ticket.StatusInProgress, ticket.StatusFailed, "Run " + leftRun + " failed at run on host-a: " + reason, rec},
	}
	for _, step := range steps {
		if _, err := own.Transition(t.Context(), tb.ID, []string{step.from}, step.to, step.comment, step.rec); err != nil {
			t.Fatal(err)
		}
	}

	l.end(t)
	d.await("the adopted run's end to be judged", func() bool {
		return d.server.children.Count() == 0 && strings.Contains(d.logged.String(), "returned to ready")
	})
	if said(d.logged.String(), "adopted run ended", "run="+leftRun, "exit=unknown") != 1 {
		t.Errorf("the end was not said once:\n%s", d.logged.String())
	}
	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Fatalf("the ticket: %+v, %v", got, err)
	}
	if cm := got.Comments[len(got.Comments)-1]; cm.Author != config.ActorSaasy || cm.Run != leftRun || !strings.HasPrefix(cm.Text, "retry 1 of 2 after run "+leftRun+" failed at run: ") {
		t.Errorf("the retry's comment: %+v", cm)
	}
	d.tick()
	d.await("the ticket to be picked again", func() bool { return d.started(tb.ID) })
	d.finish(tb.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Rule 1: a held lock whose run has no record yet is a run before its claim:
// one line says so, and the lock is looked at again each tick; it holds no lane,
// so another ticket of its repository starts; the run is adopted at the first
// tick that finds its record.
func TestARunBeforeItsClaimIsAdoptedOnceItsRecordIsThere(t *testing.T) {
	d := newDispatcherOn(t, []string{"b", "c"}, map[string]string{"b": onApi["b"], "c": onApi["c"]}, 2)
	tb := d.file("b", "claimed late", false, ticket.PriorityNormal)
	holdLockAt(t, d.p.TicketLock("p", tb.ID)) // as its run holds it
	next := d.file("c", "c's, on its repository", false, ticket.PriorityHigh)
	d.mode(next.ID, "claim")
	l := startLiveRun(t, d.p, "b", leftRun, false)
	d.start()
	d.await("c's start", func() bool { return d.started(next.ID) })
	d.tick()
	if n := d.server.children.Count(); n != 1 || d.started(tb.ID) {
		t.Fatalf("before its claim: %d children, its own ticket started %v", n, d.started(tb.ID))
	}
	if n := said(d.logged.String(), "builder=b"); n != 1 || said(d.logged.String(), "a run before its claim holds its run lock", "run="+leftRun) != 1 {
		t.Errorf("said %d lines of b, want the one:\n%s", n, d.logged.String())
	}

	plantRecord(t, d.p, tb, leftRun, d.clock.Now(), nil)
	d.tick()
	if !d.server.children.Running(tb.ID) || said(d.logged.String(), "run adopted", "run="+leftRun) != 1 || d.started(tb.ID) {
		t.Fatalf("once its record is there:\n%s", d.logged.String())
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
	if !l.termed() || !l.ended() {
		t.Error("the run adopted was not stopped with the daemon")
	}
}

// Rule 1: a run before its claim counts under the cap, as the run it becomes
// once adopted does: with a cap of one, another Builder's ticket is not
// started beside it, at the tick before its record is there or the one that
// adopts it; once it ends, the ticket is. The run holds no place, as an older
// saasy's does not, so it is counted by its own lock and then as adopted.
func TestARunBeforeItsClaimCountsUnderTheCap(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c"}, 1)
	tb := d.file("b", "claimed late", false, ticket.PriorityNormal)
	tc := d.file("c", "c's", false, ticket.PriorityHigh)
	d.mode(tc.ID, "claim")
	l := startLiveRun(t, d.p, "b", leftRun, false)
	d.start()
	d.tick()
	if n := d.server.counted(t); n != 1 || d.started(tc.ID) {
		t.Fatalf("a run before its claim is counted %d times; beside it, over the cap of one, c's started %v\n%s", n, d.started(tc.ID), d.logged.String())
	}
	plantRecord(t, d.p, tb, leftRun, d.clock.Now(), nil)
	d.tick()
	if n := d.server.counted(t); n != 1 || !d.server.children.Running(tb.ID) || d.started(tc.ID) {
		t.Fatalf("once adopted: %v, counted %d times, c's started %v\n%s", d.server.children.Running(tb.ID), n, d.started(tc.ID), d.logged.String())
	}
	l.end(t)
	d.await("the adopted run's end", func() bool { return d.server.children.Count() == 0 })
	d.tick()
	d.await("c's ticket to be started with room under the cap", func() bool { return d.started(tc.ID) })
	d.finish(tc.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Rule 1: a probe that finds no lock file while an adopted run's process lives
// is not the run's end: the run goes on, adopted, and it is said once its
// process has lived past the grace a run's own end takes; its end is then its
// process's.
func TestAMissingLockFileDoesNotEndAnAdoptedRun(t *testing.T) {
	was, grace := adoptedPoll, lockGoneGrace
	adoptedPoll, lockGoneGrace = 50*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { adoptedPoll, lockGoneGrace = was, grace })
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "its lock file removed", false, ticket.PriorityNormal)
	plantRecord(t, d.p, tb, leftRun, d.clock.Now(), nil)
	l := startLiveRun(t, d.p, "b", leftRun, false)
	d.start()
	d.await("the adoption", func() bool { return d.server.children.Running(tb.ID) })
	if err := os.Remove(d.p.RunLock("p", "b", leftRun)); err != nil {
		t.Fatal(err)
	}
	d.await("the missing file to be said", func() bool { return said(d.logged.String(), "lock file is not there") > 0 })
	time.Sleep(10 * adoptedPoll)
	if log := d.logged.String(); !d.server.children.Running(tb.ID) || strings.Contains(log, "adopted run ended") || said(log, "lock file is not there, and its process lives", "run="+leftRun) != 1 {
		t.Fatalf("the adopted run with its lock file gone:\n%s", log)
	}
	l.end(t)
	d.await("the adopted run's end, its process's", func() bool { return !d.server.children.Running(tb.ID) })
	if said(d.logged.String(), "adopted run ended", "run="+leftRun) != 1 {
		t.Errorf("the end was not said once:\n%s", d.logged.String())
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Rule 1: a run started by hand in its parent's process group, as a script
// starts it, fails the leader check alone; its record saying no daemon started
// it, it is said as a hand run, at Info, and not as an unknown. Its ticket holds
// its repository's lane as either's would.
func TestAHandRunInItsParentsGroupIsSaidAsAHandRun(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "run by hand from a script", false, ticket.PriorityNormal)
	next := d.file("b", "b's next", false, ticket.PriorityHigh)
	d.mode(next.ID, "claim")
	d.claimed(tb, leftRun)
	plantRecord(t, d.p, tb, leftRun, d.clock.Now(), func(r *ticket.RunRecord) { r.Unattended = false })
	sleeper := exec.Command("sleep", "300")
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sleeper.Process.Kill(); _ = sleeper.Wait() })
	writeLockLine(t, holdLock(t, d.p, "b", leftRun), run.LockLine(leftRun, sleeper.Process.Pid, time.Now()))
	d.start()
	d.tick()
	log := d.logged.String()
	if said(log, "level=INFO", "a run started by hand holds its run lock", "run="+leftRun) != 1 || strings.Contains(log, "not confirmed as its run's") || d.started(next.ID) {
		t.Errorf("the hand run in its parent's group, b's next started %v:\n%s", d.started(next.ID), log)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Rule 1: a confirmed run whose record does not say a daemon started it is a
// hand run: counted as its Builder's, said once, and left alone, through the
// daemon's stop too.
func TestAHandRunIsCountedAndLeftAlone(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "run by hand", false, ticket.PriorityNormal)
	next := d.file("b", "b's next", false, ticket.PriorityHigh)
	d.mode(next.ID, "claim")
	d.claimed(tb, leftRun)
	plantRecord(t, d.p, tb, leftRun, d.clock.Now(), func(r *ticket.RunRecord) { r.Unattended = false })
	l := startLiveRun(t, d.p, "b", leftRun, false)
	d.start()
	d.tick()
	d.tick()
	if n := d.server.children.Count(); n != 0 || d.started(next.ID) {
		t.Fatalf("a hand run: %d children, b's next started %v", n, d.started(next.ID))
	}
	if said(d.logged.String(), "a run started by hand holds its run lock", "builder=b", "run="+leftRun) != 1 {
		t.Errorf("the hand run was not said once:\n%s", d.logged.String())
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
	if l.termed() || l.ended() || syscall.Kill(l.pid, 0) != nil {
		t.Errorf("the hand run after the daemon's stop: signalled %v, ended %v", l.termed(), l.ended())
	}
}

// Rule 1: a held lock whose process is not confirmed as its run's is an
// unknown, though its record says a daemon started the run: a line that names
// the test's own process (no group leader under go test), a process that is in
// another's group, one that started after the lock's time, one that is gone,
// or no line a run writes. Each is said once and left alone, and its ticket,
// whose lock its run holds too, starts once both locks are free.
func TestALockWhoseProcessIsNotConfirmedIsLeftAlone(t *testing.T) {
	builders := []string{"c", "e", "f", "g"}
	if syscall.Getpgrp() != os.Getpid() {
		builders = append(builders, "b")
	} else {
		t.Log("the test's process leads its own group; its own pid is no case here")
	}
	d := newDispatcher(t, builders, 5)
	sleeper := func(group bool) int {
		cmd := exec.Command("sleep", "300")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: group}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		return cmd.Process.Pid
	}
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// Each a run of its own, whose record is the daemon's: only its process
	// is not confirmed.
	runOf := func(b string) string { return "33333333-4444-4555-8666-0000000000" + hex.EncodeToString([]byte(b))[:2] }
	lines := map[string]string{
		"b": run.LockLine(runOf("b"), os.Getpid(), now),
		"c": run.LockLine(runOf("c"), sleeper(false), now),
		"e": "the lock of a run that never said which\n",
		"f": run.LockLine(runOf("f"), sleeper(true), now.Add(-time.Hour)),
		"g": run.LockLine(runOf("g"), gone.Process.Pid, now),
	}
	locks, ticketLocks := map[string]*os.File{}, map[string]*os.File{}
	tickets := map[string]*ticket.Ticket{}
	for _, b := range builders {
		tk := d.file(b, b+"'s", false, ticket.PriorityNormal)
		d.mode(tk.ID, "claim")
		tickets[b] = tk
		ticketLocks[b] = holdLockAt(t, d.p.TicketLock("p", tk.ID))
		locks[b] = holdLock(t, d.p, b, runOf(b))
		writeLockLine(t, locks[b], lines[b])
		plantRecord(t, d.p, tk, runOf(b), d.clock.Now(), nil)
	}
	d.start()
	d.tick()
	if n := d.server.children.Count(); n != 0 {
		t.Fatalf("%d runs adopted, want none\n%s", n, d.logged.String())
	}
	whys := map[string]string{
		"b": "does not lead its own process group", "c": "does not lead its own process group",
		"e": "is not the line a run writes", "f": "after the lock was taken", "g": "is gone",
	}
	for _, b := range builders {
		if d.started(tickets[b].ID) {
			t.Errorf("a ticket of %s was started while its lock is held", b)
		}
		if said(d.logged.String(), "builder="+b+" ") != 1 || said(d.logged.String(), "not confirmed as its run's", "builder="+b+" ", whys[b]) != 1 {
			t.Errorf("the unknown of %s was not said once, with %q:\n%s", b, whys[b], d.logged.String())
		}
	}

	must(t, locks["c"].Close())
	must(t, ticketLocks["c"].Close())
	d.tick()
	d.await("c's ticket to be started once its lock freed", func() bool { return d.started(tickets["c"].ID) })
	if said(d.logged.String(), "the run lock is free", "builder=c ") != 1 {
		t.Errorf("c's free lock was not said:\n%s", d.logged.String())
	}
	d.finish(tickets["c"].ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A run the daemon has not adopted is never signalled: a run before its claim,
// though it goes on past the default bound of two hours and the backstop's
// five and twenty-two minutes on the daemon's clock, counted from its lock's
// time, nor at the daemon's stop; nor, at the stop, the process of a lock not
// confirmed as its run's, here a group leader whose lock's time is an hour
// before it started. The daemon's clock starts weeks before the locks' times,
// which are the real time, as the kernel's start times are: it is moved past
// them first.
func TestARunTheDaemonHasNotAdoptedIsNeverSignalled(t *testing.T) {
	const unknownRun = "33333333-4444-4555-8666-888888888888"
	d := newDispatcher(t, []string{"b", "c"}, 2)
	before := startLiveRun(t, d.p, "b", leftRun, false)
	unknown := startLiveRun(t, d.p, "c", unknownRun, false)
	lock, err := os.OpenFile(d.p.RunLock("p", "c", unknownRun), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	writeLockLine(t, lock, run.LockLine(unknownRun, unknown.pid, time.Now().Add(-time.Hour)))
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	d.start()
	log := d.logged.String()
	if said(log, "a run before its claim holds its run lock", "builder=b ") != 1 || said(log, "not confirmed as its run's", "builder=c ", "after the lock was taken") != 1 {
		t.Fatalf("the locks at the start:\n%s", log)
	}
	untouched := func(when string) {
		t.Helper()
		time.Sleep(300 * time.Millisecond)
		for name, l := range map[string]*liveRun{"the run before its claim": before, "the unknown's process": unknown} {
			if l.termed() || l.ended() || syscall.Kill(-l.session, 0) != nil {
				t.Errorf("%s %s: signalled %v, ended %v\n%s", name, when, l.termed(), l.ended(), d.logged.String())
			}
		}
	}
	d.clock.Advance(time.Since(d.clock.Now()))
	d.tick()
	d.clock.Advance(2*time.Hour + 5*time.Minute)
	d.tick()
	d.clock.Advance(22 * time.Minute)
	d.tick()
	untouched("past the default bound and the backstop's times")
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
	untouched("after the daemon's stop")
}

// A hand run's lock that frees writes nothing to its ticket: the Builder is
// free again, said once, and the ticket the run left in progress is as it
// was, through the ticks after.
func TestAHandRunsLockThatFreesWritesNothingToItsTicket(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "run by hand", false, ticket.PriorityNormal)
	d.plantDead(tb, leftRun, "host-a", d.clock.Now(), func(r *ticket.RunRecord) { r.Unattended = false })
	l := startLiveRun(t, d.p, "b", leftRun, false)
	d.start()
	if said(d.logged.String(), "a run started by hand holds its run lock", "run="+leftRun) != 1 {
		t.Fatalf("the hand run at the start:\n%s", d.logged.String())
	}
	before, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || before.Status != ticket.StatusInProgress {
		t.Fatalf("the ticket before the lock frees: %+v, %v", before, err)
	}
	l.end(t)
	d.await("the hand run to end", l.ended)
	d.tick()
	d.tick()
	if said(d.logged.String(), "the run lock is free", "builder=b ", `was="`+lockHandRun+`"`) != 1 {
		t.Errorf("the free lock was not said once:\n%s", d.logged.String())
	}
	if got, err := d.server.svc.Store.ReadTicket(tb.ID); err != nil || got.Status != ticket.StatusInProgress || got.Version != before.Version {
		t.Errorf("the ticket after the hand run's lock freed: %+v, %v\n%s", got, err, d.logged.String())
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A held run lock that cannot be opened, at mode 000, is not known, said once,
// and holds back no ticket: a lane is a ticket's, so a ticket whose own lock is
// free starts beside it.
func TestARunLockThatCannotBeOpenedHoldsBackNoTicket(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a file whatever its mode")
	}
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "b's", false, ticket.PriorityNormal)
	d.mode(tb.ID, "claim")
	writeLockLine(t, holdLock(t, d.p, "b", leftRun), run.LockLine(leftRun, os.Getpid(), time.Now()))
	path := d.p.RunLock("p", "b", leftRun)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	d.start()
	d.tick()
	d.await("b's ticket beside the lock", func() bool { return d.started(tb.ID) })
	if said(d.logged.String(), "not confirmed as its run's", "builder=b ", "opening the run lock") != 1 || said(d.logged.String(), "level=WARN", "builder=b ") != 1 {
		t.Errorf("that the lock could not be opened was not said once:\n%s", d.logged.String())
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}
