//go:build integration

package daemon

import (
	"context"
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
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// plantDead writes what a run of tk on machine left when its process died:
// its record, started at started and bound to ten minutes (plantRecord),
// changed by change, and its moves to in_progress pushed to the records as
// the run, from the Chief's clone; and, for a run of host-a, this
// machine's copy of its record. It holds no lock, and returns the record.
func (d *dispatcher) plantDead(tk *ticket.Ticket, runID, machine string, started time.Time, change func(*ticket.RunRecord)) *ticket.RunRecord {
	d.t.Helper()
	rec := plantRecord(d.t, d.p, tk, runID, started, func(r *ticket.RunRecord) {
		r.Machine = machine
		if change != nil {
			change(r)
		}
	})
	if err := d.mayor.Refresh(context.Background()); err != nil {
		d.t.Fatal(err)
	}
	own := d.mayor.As(config.ActorSaasy, runID)
	for _, step := range [][2]string{{ticket.StatusReady, ticket.StatusClaimed}, {ticket.StatusClaimed, ticket.StatusInProgress}} {
		if _, err := own.Transition(context.Background(), tk.ID, []string{step[0]}, step[1], "", rec); err != nil {
			d.t.Fatal(err)
		}
	}
	if machine != "host-a" {
		if err := os.RemoveAll(d.p.Run(runID)); err != nil {
			d.t.Fatal(err)
		}
	}
	return rec
}

// startSession starts a stand-in for what is left of a run's session: a
// shell in a process group of its own, with args on its command line, whose
// group the test writes to the run's directory as the launcher writes it. It
// starts a sleep in its group, notes each stop signal (termed), and ends on
// it, or with hang goes on until it is killed (ended).
func startSession(t *testing.T, p config.Paths, runID string, hang bool, args ...string) *liveRun {
	t.Helper()
	script := `trap 'echo term >> "$0/term"; exit 1' TERM; : > "$0/ready"; sleep 300 & wait`
	if hang {
		script = `trap 'echo term >> "$0/term"' TERM; : > "$0/ready"; while :; do sleep 300 & wait; done`
	}
	l := &liveRun{record: t.TempDir(), done: make(chan struct{})}
	cmd := exec.Command("/bin/sh", append([]string{"-c", script, l.record}, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	l.pid = cmd.Process.Pid
	go func() { _ = cmd.Wait(); close(l.done) }()
	t.Cleanup(func() { _ = syscall.Kill(-l.pid, syscall.SIGKILL); <-l.done })
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Lstat(filepath.Join(l.record, "ready")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the session's stand-in did not start")
		}
	}
	writeGroup(t, p, runID, l.pid)
	return l
}

// writeGroup writes pgid as the session's process group of the run.
func writeGroup(t *testing.T, p config.Paths, runID string, pgid int) {
	t.Helper()
	if err := os.MkdirAll(p.Run(runID), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Run(runID), runner.GroupFile), []byte(strconv.Itoa(pgid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func groupLeft(p config.Paths, runID string) bool {
	_, err := os.Lstat(filepath.Join(p.Run(runID), runner.GroupFile))
	return err == nil
}

// Rule 2 of the reconcile, the dead runs: a ticket left in_progress by a run
// of this machine's whose process is gone (no lock, no child) is a dead run.
// Before anything is written, its session's group, whose leader carries
// --session-id and the run, is sent the stop signal and ends on it, and the
// group file is removed; then the ticket is failed at run with the dead run's
// reason, "the run's process is gone" (reasonGone), its record completed, as
// saasy with the run's ID, and judged: no verified commit, so returned to
// ready with retry 1. A dead run a person started is failed and not tried
// again.
func TestADeadRunAtStartIsFailedAndJudgedOnceItsSessionIsStopped(t *testing.T) {
	const handRun = "33333333-4444-4555-8666-000000000001"
	d := newDispatcher(t, []string{"b", "c"}, 2)
	tb := d.file("b", "dead", false, ticket.PriorityNormal)
	d.plantDead(tb, leftRun, "host-a", d.clock.Now(), nil)
	sess := startSession(t, d.p, leftRun, false, "--session-id", leftRun)
	tc := d.file("c", "dead, run by hand", false, ticket.PriorityNormal)
	d.plantDead(tc, handRun, "host-a", d.clock.Now(), func(r *ticket.RunRecord) { r.Unattended = false })
	d.start()

	if got, err := d.server.svc.Store.ReadTicket(tc.ID); err != nil || got.Status != ticket.StatusFailed || got.Retries != 0 || said(d.logged.String(), "started by hand and is not tried again", "run="+handRun) != 1 {
		t.Errorf("the dead hand run's ticket: %+v, %v\n%s", got, err, d.logged.String())
	}

	d.await("the session to end", sess.ended)
	log := d.logged.String()
	stopped, failed := strings.Index(log, "a session left by a run that is not going is stopped"), strings.Index(log, "a dead run's ticket is failed")
	if !sess.termed() || stopped < 0 || failed < stopped || groupLeft(d.p, leftRun) {
		t.Errorf("the session: signalled %v, its file left %v, stopped before the write %v\n%s", sess.termed(), groupLeft(d.p, leftRun), stopped >= 0 && failed > stopped, log)
	}
	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || got.Status != ticket.StatusReady || got.Retries != 1 || len(got.Comments) < 2 {
		t.Fatalf("the ticket: %+v, %v", got, err)
	}
	fail, retry := got.Comments[len(got.Comments)-2], got.Comments[len(got.Comments)-1]
	if fail.Author != config.ActorSaasy || fail.Run != leftRun || fail.Text != "Run "+leftRun+" failed at run on host-a: "+reasonGone {
		t.Errorf("the failure's comment: %+v", fail)
	}
	if retry.Run != leftRun || retry.Text != "retry 1 of 2 after run "+leftRun+" failed at run: "+reasonGone+" (returned to ready)" {
		t.Errorf("the retry's comment: %+v", retry)
	}
	ran, err := d.server.svc.Store.ReadRun(leftRun)
	if err != nil || ran.Status != ticket.StatusFailed || ran.Failure == nil || ran.Failure.Stage != run.StageRun || ran.Failure.Reason != reasonGone || ran.EndedAt == nil || !ran.EndedAt.Equal(d.clock.Now()) {
		t.Errorf("the run's record: %+v, %v", ran, err)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Rule 2 after a failed pull: a daemon whose start cannot pull the
// records (their remote moved aside once the lease is taken) fails no dead
// run then, nor at a tick whose pull fails too. At the first tick whose pull
// succeeds, before its pick, the dead run is failed and judged: returned to
// ready with retry 1, its session stopped first.
func TestRuleTwoRunsAtTheFirstTickWhosePullSucceeds(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "dead while origin was away", false, ticket.PriorityNormal)
	d.plantDead(tb, leftRun, "host-a", d.clock.Now(), nil)
	away := d.remote + ".away"
	d.opts.leaseSet = func(*Lease) {
		if err := os.Rename(d.remote, away); err != nil {
			t.Error(err)
		}
	}
	d.start()
	d.tick()
	if log := d.logged.String(); said(log, "no dead run is failed now", "the first tick whose pull succeeds") != 1 || strings.Contains(log, "a dead run's ticket is failed") {
		t.Fatalf("with the records' remote away:\n%s", log)
	}
	why := logLine(d.logged.String(), "no dead run")
	testutil.SaysEach(t, "the delayed check of dead runs", why, "records", "could not be fetched", "git fetch", d.remote)
	sess := startSession(t, d.p, leftRun, false, "--session-id", leftRun)

	if err := os.Rename(away, d.remote); err != nil {
		t.Fatal(err)
	}
	d.tick()
	log := d.logged.String()
	if looked, failed := strings.Index(log, "the dead runs the start could not look at are looked at now"), strings.Index(log, "a dead run's ticket is failed"); looked < 0 || failed < looked {
		t.Errorf("rule 2 at the tick:\n%s", log)
	}
	d.await("the session to end", sess.ended)
	if !sess.termed() || groupLeft(d.p, leftRun) {
		t.Errorf("the session: signalled %v, its file left %v", sess.termed(), groupLeft(d.p, leftRun))
	}
	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || got.Retries != 1 || len(got.Comments) < 2 || got.Comments[len(got.Comments)-2].Text != "Run "+leftRun+" failed at run on host-a: "+reasonGone {
		t.Fatalf("the ticket: %+v, %v", got, err)
	}
	d.tick()
	if n := said(d.logged.String(), "looked at now"); n != 1 {
		t.Errorf("rule 2 was run at %d ticks, want the one", n)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Rule 2: a dead run with a verified commit is judged gate again: its ticket
// is left failed with retry 1 and the gate-again owed, which the first tick
// starts. Its session, which goes on after the stop signal, is killed once its
// grace is over.
func TestADeadRunWithAVerifiedCommitIsOwedAGateAgain(t *testing.T) {
	was := sessionGrace
	sessionGrace = time.Second
	t.Cleanup(func() { sessionGrace = was })
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "dead after its commit", false, ticket.PriorityNormal)
	d.mode(tb.ID, "claim") // or the gate-again is refused, which the ticket says last
	d.plantDead(tb, leftRun, "host-a", d.clock.Now(), func(r *ticket.RunRecord) { r.VerifiedCommit = strings.Repeat("a", 40) })
	sess := startSession(t, d.p, leftRun, true, "--session-id", leftRun)
	began := time.Now()
	d.start()

	d.await("the session to be killed", sess.ended)
	if !sess.termed() || time.Since(began) < sessionGrace || said(d.logged.String(), "still there after its grace; it is killed", "pgid="+strconv.Itoa(sess.pid)) != 1 {
		t.Errorf("the session that ignores the stop signal: signalled %v, after %s\n%s", sess.termed(), time.Since(began), d.logged.String())
	}
	d.await("the gate-again owed to be started", func() bool { return d.started(tb.ID) })
	if args, _ := os.ReadFile(filepath.Join(d.record, "args-"+tb.ID)); !strings.Contains(string(args), "--gate-again\n--unattended\n") {
		t.Errorf("the run started: %q", args)
	}
	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || got.Status != ticket.StatusFailed || got.Retries != 1 || !strings.HasSuffix(got.Comments[len(got.Comments)-1].Text, "(a gate-again is owed)") {
		t.Fatalf("the ticket: %+v, %v", got, err)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Rule 2: the session.pgid a run not going left (no lock, no child) is removed
// at start, its group checked first: one with no member carrying --session-id
// and the run is not signalled; one that is gone, or another user's, is not
// signalled; one whose leader is gone and whose member with the flag lives is
// stopped. A run of another project is left. A ticket whose run holds its lock
// here, under a line whose process is not confirmed, is no dead run: neither
// failed nor its session signalled.
func TestALeftSessionGroupIsCheckedAndItsFileRemoved(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c"}, 2)
	tb := d.file("b", "ran before", false, ticket.PriorityNormal)
	runOf := func(n int) string { return "44444444-4444-4555-8666-0000000000" + strconv.Itoa(10+n) }
	for n := 1; n <= 5; n++ {
		plantRecord(t, d.p, tb, runOf(n), d.clock.Now(), func(r *ticket.RunRecord) {
			r.Status, r.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: run.StageGate, Reason: "x"}
			if n == 5 {
				r.Project = "q"
			}
		})
	}
	unflagged := startSession(t, d.p, runOf(1), false)
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	writeGroup(t, d.p, runOf(2), gone.Process.Pid)
	rootGroup := 0
	for pid := 2; pid < 5000 && rootGroup == 0; pid++ {
		if f, err := (kernelProcs{}).facts(pid); err == nil && f.RUID == 0 && f.PGID == pid && !f.Zombie {
			rootGroup = pid
			writeGroup(t, d.p, runOf(3), pid)
		}
	}
	// A group whose leader started a member carrying the flag and ended, as
	// a sandbox runtime killed with -9 leaves its session's processes.
	leaderGone := exec.Command("/bin/sh", "-c", `perl -e 'sleep 300' -- "$@" & echo $! > "$0/member"`, t.TempDir(), "--session-id", runOf(4))
	leaderGone.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := leaderGone.Run(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-leaderGone.Process.Pid, syscall.SIGKILL) })
	raw, _ := os.ReadFile(filepath.Join(leaderGone.Args[3], "member"))
	member, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	writeGroup(t, d.p, runOf(4), leaderGone.Process.Pid)
	otherProject := startSession(t, d.p, runOf(5), false, "--session-id", runOf(5))
	// c's run holds its lock: the line names a process that does not lead
	// its group, so rule 1 leaves it as an unknown.
	tc := d.file("c", "going", false, ticket.PriorityNormal)
	d.plantDead(tc, runOf(6), "host-a", d.clock.Now(), nil)
	going := startSession(t, d.p, runOf(6), false, "--session-id", runOf(6))
	sleeper := exec.Command("sleep", "300")
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sleeper.Process.Kill(); _ = sleeper.Wait() })
	writeLockLine(t, holdLock(t, d.p, "c", runOf(6)), run.LockLine(runOf(6), sleeper.Process.Pid, time.Now()))
	d.start()
	d.tick()

	log := d.logged.String()
	for n, want := range map[int]string{1: "--session-id " + runOf(1) + " in its command line", 2: "has no live member", 3: "is not this user's", 4: "is stopped"} {
		if n == 3 && rootGroup == 0 {
			t.Log("no group of root's was found below process 5000; the case is the fake table's")
			continue
		}
		if groupLeft(d.p, runOf(n)) || said(log, "run="+runOf(n), want) != 1 {
			t.Errorf("run %d: its file left %v, or %q not said once\n%s", n, groupLeft(d.p, runOf(n)), want, log)
		}
	}
	if unflagged.termed() || unflagged.ended() {
		t.Error("a group with no member carrying the flag was signalled")
	}
	d.await("the member the leader left to be stopped", func() bool { return errors.Is(syscall.Kill(member, 0), syscall.ESRCH) })
	if otherProject.termed() || !groupLeft(d.p, runOf(5)) || going.termed() || !groupLeft(d.p, runOf(6)) {
		t.Errorf("another project's session signalled %v, its file left %v; a going run's session signalled %v, its file left %v", otherProject.termed(), groupLeft(d.p, runOf(5)), going.termed(), groupLeft(d.p, runOf(6)))
	}
	if got, err := d.server.svc.Store.ReadTicket(tc.ID); err != nil || got.Status != ticket.StatusInProgress {
		t.Errorf("the ticket whose run holds its lock: %+v, %v", got, err)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Rule 3: at each tick, the lease holder fails a ticket whose run, on any
// machine, started more than its bound and thirty minutes ago by the records,
// with no process looked for, the comment naming the machine and the bound,
// and judges it; one within that time on another machine is left, until it is
// past. A ticket mid-state with no run record is left and said once; one whose
// run opened its pull request is not failed, said once with the command that
// sets it.
func TestARunPastItsBoundIsFailedByTheLeaseHolderOnAnyMachine(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c", "e", "f"}, 2)
	now := d.clock.Now()
	const runB, runC, runF = "55555555-4444-4555-8666-000000000001", "55555555-4444-4555-8666-000000000002", "55555555-4444-4555-8666-000000000003"
	tb := d.file("b", "past its bound", false, ticket.PriorityNormal)
	d.plantDead(tb, runB, "host-b", now.Add(-(10*time.Minute + deadPast + time.Second)), nil)
	tc := d.file("c", "within its bound", false, ticket.PriorityNormal)
	d.plantDead(tc, runC, "host-b", now.Add(-10*time.Minute), nil)
	te := d.file("e", "set in progress by hand", false, ticket.PriorityNormal)
	if _, err := d.mayor.SetStatus(context.Background(), te.ID, ticket.StatusInProgress); err != nil {
		t.Fatal(err)
	}
	tf := d.file("f", "opened its pull request", false, ticket.PriorityNormal)
	d.plantDead(tf, runF, "host-b", now.Add(-time.Hour), func(r *ticket.RunRecord) { r.PRURL = "https://example.invalid/pr/9" })
	d.start()

	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Fatalf("the ticket past its bound: %+v, %v", got, err)
	}
	if fail := got.Comments[len(got.Comments)-2]; fail.Run != runB || !strings.HasPrefix(fail.Text, "Run "+runB+" failed at run on host-b: the run had not ended 30m0s after its time limit of 10m0s (limits.run_timeout)") {
		t.Errorf("the failure's comment: %+v", fail)
	}
	for _, step := range []time.Duration{15 * time.Minute, 15*time.Minute - time.Second} {
		d.clock.Advance(step)
		d.tick()
		if got, err := d.server.svc.Store.ReadTicket(tc.ID); err != nil || got.Status != ticket.StatusInProgress {
			t.Fatalf("the ticket within its bound and thirty minutes: %+v, %v", got, err)
		}
	}
	d.clock.Advance(2 * time.Second)
	d.tick()
	if got, err := d.server.svc.Store.ReadTicket(tc.ID); err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Errorf("the ticket once past its bound and thirty minutes: %+v, %v", got, err)
	}
	log := d.logged.String()
	if said(log, "has no run record that stands where it does", "ticket="+te.ID) != 1 {
		t.Errorf("the ticket with no run record was not said once:\n%s", log)
	}
	if got, err := d.server.svc.Store.ReadTicket(tf.ID); err != nil || got.Status != ticket.StatusInProgress || said(log, "failure is not recorded", "ticket="+tf.ID, "opened its pull request", "saasy ticket update "+tf.ID+" --status in_review") != 1 {
		t.Errorf("the run that opened its pull request: %+v, %v\n%s", got, err, log)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Rule 3: a run of another machine past its bound whose record has a verified
// commit, which the table judges gate again, waits instead: its ticket is
// failed, no retry is spent and no gate-again started here, since the commit
// is in that machine's clone, and the comment says a gate-again is owed on
// that machine.
func TestAnotherMachinesRunPastItsBoundWithACommitWaits(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	const runB = "55555555-4444-4555-8666-000000000004"
	tb := d.file("b", "past its bound with a commit", false, ticket.PriorityNormal)
	d.plantDead(tb, runB, "host-b", d.clock.Now().Add(-(10*time.Minute + deadPast + time.Second)), func(r *ticket.RunRecord) {
		r.VerifiedCommit = strings.Repeat("a", 40)
	})
	d.start()
	d.tick()
	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || got.Status != ticket.StatusFailed || got.Retries != 0 || len(got.Comments) < 2 {
		t.Fatalf("the ticket: %+v, %v", got, err)
	}
	if fail := got.Comments[len(got.Comments)-2]; !strings.HasPrefix(fail.Text, "Run "+runB+" failed at run on host-b: the run had not ended") {
		t.Errorf("the failure's comment: %+v", fail)
	}
	if owed := got.Comments[len(got.Comments)-1]; owed.Author != config.ActorSaasy || owed.Run != runB || !strings.HasPrefix(owed.Text, "no retry after run "+runB+" failed at run: ") ||
		!strings.HasSuffix(owed.Text, "(a gate-again is owed on host-b, whose clone holds the verified commit: `saasy run "+tb.ID+" --gate-again` there; where host-b's own record of the run ended blocked, its gate-again takes it up only where the run ended "+run.CapEnds()+", with its commit verified and pushed, and refuses any other blocked end, and `saasy ticket update "+tb.ID+" --status ready` returns the ticket)") {
		t.Errorf("the comment of the gate-again owed: %+v", owed)
	}
	if d.started(tb.ID) || len(d.server.owedTickets()) != 0 {
		t.Errorf("a gate-again was owed or started here: started %v, owed %v", d.started(tb.ID), d.server.owedTickets())
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Rule 3: a run of this machine's past its bound is failed and judged from
// this machine's copy of its record, not the records': a copy the run left
// failed at launch, its records write refused, keeps that failure, and is
// judged again, returned to ready. The run is found dead after the start, so
// rule 3 and not rule 2 finds it. Its ticket is filed after the start too, so
// the first tick picks nothing: a child of that pick still going at the tick
// holds its ticket from rule 3.
func TestThisMachinesRunPastItsBoundIsJudgedFromItsCopy(t *testing.T) {
	const why = "the bridge's broker could not start: the folder is not writable"
	d := newDispatcher(t, []string{"b"}, 2)
	const runB = "55555555-4444-4555-8666-000000000005"
	d.start()
	tb := d.file("b", "past its bound here", false, ticket.PriorityNormal)
	rec := d.plantDead(tb, runB, "host-a", d.clock.Now().Add(-(10*time.Minute + deadPast + time.Second)), nil)
	rec.Status, rec.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: run.StageLaunch, Reason: why}
	keepRecord(t, d.p, rec)
	d.tick()
	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || got.Status != ticket.StatusReady || got.Retries != 1 || len(got.Comments) < 2 {
		t.Fatalf("the ticket: %+v, %v\n%s", got, err, d.logged.String())
	}
	if fail := got.Comments[len(got.Comments)-2]; fail.Run != runB || fail.Text != "Run "+runB+" failed at launch on host-a: "+why {
		t.Errorf("the failure's comment: %+v", fail)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Rule 2 and the stop: a stop asked while the reconcile stops a dead run's
// session lets the run in hand finish, its failure and its retry written and
// pushed, before the lease is released.
func TestTheStopWaitsForTheReconcilesWrites(t *testing.T) {
	was := sessionGrace
	sessionGrace = 2 * time.Second
	t.Cleanup(func() { sessionGrace = was })
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "dead", false, ticket.PriorityNormal)
	d.plantDead(tb, leftRun, "host-a", d.clock.Now(), nil)
	sess := startSession(t, d.p, leftRun, true, "--session-id", leftRun)
	ctx, cancel := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, d.opts) }()
	d.await("the session's stop signal", sess.termed)
	cancel(errors.New("the test stops it"))
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve ended with: %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatalf("serve did not stop\n%s", d.logged.String())
	}
	log := d.logged.String()
	if retried, released := strings.Index(log, "returned to ready for another run"), strings.Index(log, "lease released"); retried < 0 || released < retried {
		t.Errorf("the lease went before the reconcile's writes:\n%s", log)
	}
	if err := d.mayor.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, err := d.mayor.Store.ReadTicket(tb.ID); err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Errorf("the ticket at origin: %+v, %v", got, err)
	}
}

// Rule 2, a child's end: a child of this daemon's that ends without recording
// its end, its ticket left in_progress by its run, is a dead run: its session
// is stopped, its ticket failed and judged.
func TestAChildThatEndsWithoutRecordingItsEndIsADeadRun(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "dies", false, ticket.PriorityNormal)
	d.mode(tb.ID, "script")
	for name, text := range map[string]string{"run-": leftRun, "result-": ""} {
		if err := os.WriteFile(filepath.Join(d.record, name+tb.ID), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d.start()
	d.await("the child's run ID", func() bool { return said(d.logged.String(), "ticket claimed", "run="+leftRun) == 1 })
	// What the run wrote before it died, and the session it left.
	rec := plantRecord(t, d.p, tb, leftRun, d.clock.Now(), nil)
	own := d.server.svc.As(config.ActorSaasy, leftRun)
	for _, step := range [][2]string{{ticket.StatusReady, ticket.StatusClaimed}, {ticket.StatusClaimed, ticket.StatusInProgress}} {
		if _, err := own.Transition(t.Context(), tb.ID, []string{step[0]}, step[1], "", rec); err != nil {
			t.Fatal(err)
		}
	}
	keepRecord(t, d.p, rec)
	sess := startSession(t, d.p, leftRun, false, "--session-id", leftRun)
	d.end(tb.ID)
	d.await("the dead child's end to be judged", func() bool {
		return d.server.children.Count() == 0 && strings.Contains(d.logged.String(), "returned to ready")
	})
	if !sess.termed() || groupLeft(d.p, leftRun) || said(d.logged.String(), "run ended without recording its end; it is a dead run", "run="+leftRun) != 1 {
		t.Errorf("the session: signalled %v, its file left %v\n%s", sess.termed(), groupLeft(d.p, leftRun), d.logged.String())
	}
	if got, err := d.server.svc.Store.ReadTicket(tb.ID); err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Errorf("the ticket: %+v, %v", got, err)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// startScripted starts the daemon over tk, whose child says leftRun and,
// once ended (d.end), prints result; once the child has said its run ID,
// the run's moves to in_progress are written to the records as the run, and
// this machine's copy of its record is kept, changed by keep.
func (d *dispatcher) startScripted(tk *ticket.Ticket, result string, keep func(*ticket.RunRecord)) {
	d.t.Helper()
	d.mode(tk.ID, "script")
	for name, text := range map[string]string{"run-": leftRun, "result-": result} {
		if err := os.WriteFile(filepath.Join(d.record, name+tk.ID), []byte(text), 0o644); err != nil {
			d.t.Fatal(err)
		}
	}
	d.start()
	d.await("the child's run ID", func() bool { return said(d.logged.String(), "ticket claimed", "run="+leftRun) == 1 })
	rec := plantRecord(d.t, d.p, tk, leftRun, d.clock.Now(), nil)
	own := d.server.svc.As(config.ActorSaasy, leftRun)
	for _, step := range [][2]string{{ticket.StatusReady, ticket.StatusClaimed}, {ticket.StatusClaimed, ticket.StatusInProgress}} {
		if _, err := own.Transition(d.t.Context(), tk.ID, []string{step[0]}, step[1], "", rec); err != nil {
			d.t.Fatal(err)
		}
	}
	if keep != nil {
		keep(rec)
	}
	keepRecord(d.t, d.p, rec)
}

// Rule 2, a child's end: a run that failed, kept its failure in this
// machine's copy, and could not write it to the records (the write refused,
// origin down) prints its result with its failure and ends, its ticket left
// in_progress by its run. Whatever it printed, it is a dead run: the ticket
// is failed from the copy, with the stage and the reason the run left there,
// not the dead run's, and judged: at launch, so returned to ready.
func TestAChildWhoseRecordsWriteFailedIsADeadRun(t *testing.T) {
	const why = "writing the run's copy of the review levels: no space left on device"
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "its failure not written", false, ticket.PriorityNormal)
	// What a run prints when its failure could not be recorded: the ticket
	// as it last moved it, and the failure (run.attempt.fail).
	result := `{"run_id": "` + leftRun + `", "ticket": "` + tb.ID + `", "status": "in_progress", "failure": {"stage": "launch", "reason": "` + why + `"}}`
	d.startScripted(tb, result, func(r *ticket.RunRecord) {
		ended := d.clock.Now()
		r.Status, r.EndedAt, r.Failure = ticket.StatusFailed, &ended, &ticket.RunFailure{Stage: run.StageLaunch, Reason: why}
	})
	d.end(tb.ID)
	d.await("the child's end to be judged", func() bool {
		return d.server.children.Count() == 0 && strings.Contains(d.logged.String(), "returned to ready")
	})
	if said(d.logged.String(), "run ended without recording its end; it is a dead run", "run="+leftRun, "status=failed", "ticket_status=in_progress") != 1 {
		t.Errorf("the dead run was not said:\n%s", d.logged.String())
	}
	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || got.Status != ticket.StatusReady || got.Retries != 1 || len(got.Comments) < 2 {
		t.Fatalf("the ticket: %+v, %v", got, err)
	}
	if fail := got.Comments[len(got.Comments)-2]; fail.Run != leftRun || fail.Text != "Run "+leftRun+" failed at launch on host-a: "+why {
		t.Errorf("the failure's comment: %+v", fail)
	}
	if retry := got.Comments[len(got.Comments)-1]; retry.Text != "retry 1 of 2 after run "+leftRun+" failed at launch: "+why+" (returned to ready)" {
		t.Errorf("the retry's comment: %+v", retry)
	}
	if ran, err := d.server.svc.Store.ReadRun(leftRun); err != nil || ran.Status != ticket.StatusFailed || ran.Failure == nil || ran.Failure.Stage != run.StageLaunch || ran.Failure.Reason != why {
		t.Errorf("the run's record: %+v, %v", ran, err)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A blocked copy is the run's own end: a run that ended blocked, kept
// that in this machine's copy, and could not write it to the records, its
// ticket left verifying, ends as the run ended it: the ticket is moved to
// blocked from the copy, with the comment the run's own write would have
// left, no retry is counted, and nothing is judged.
func TestAKeptCopyAtBlockedEndsTheTicketBlocked(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "blocked, its write failed", false, ticket.PriorityNormal)
	result := `{"run_id": "` + leftRun + `", "ticket": "` + tb.ID + `", "status": "verifying"}`
	d.startScripted(tb, result, func(r *ticket.RunRecord) {
		r.Branch, r.VerifiedCommit, r.Pushed = "agent/b/"+tb.ID, strings.Repeat("c", 40), true
		if _, err := d.server.svc.As(config.ActorSaasy, leftRun).Transition(d.t.Context(), tb.ID, []string{ticket.StatusInProgress}, ticket.StatusVerifying, "", r); err != nil {
			d.t.Fatal(err)
		}
		ended := d.clock.Now()
		r.Status, r.EndedAt, r.SessionEnd, r.Outcome = ticket.StatusBlocked, &ended, ticket.SessionCap, "error_max_budget_usd"
	})
	d.end(tb.ID)
	d.await("the child's end to be handled", func() bool {
		return d.server.children.Count() == 0 && strings.Contains(d.logged.String(), "run ended blocked, its branch at origin")
	})
	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || got.Status != ticket.StatusBlocked || got.Retries != 0 {
		t.Fatalf("the ticket: %+v, %v\n%s", got, err, d.logged.String())
	}
	want := "Run " + leftRun + " ended blocked on host-a: the session reached a cap of its own (error_max_budget_usd). The branch agent/b/" + tb.ID + " is at origin at cccccccccc."
	if last := got.Comments[len(got.Comments)-1]; last.Run != leftRun || !strings.HasPrefix(last.Text, want) {
		t.Errorf("the comment: %+v", last)
	}
	if ran, err := d.server.svc.Store.ReadRun(leftRun); err != nil || ran.Status != ticket.StatusBlocked || ran.Failure != nil {
		t.Errorf("the run's record: %+v, %v", ran, err)
	}
	if log := d.logged.String(); strings.Contains(log, "judged=") || said(log, "run ended blocked and could not record it", "run="+leftRun) != 1 {
		t.Errorf("the end was said as:\n%s", log)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// The same at the kill and past the bound: a kept copy at blocked is the
// run's own end for the backstop's kill (failKilled) and for rule 3, as for a
// child's end: the ticket is moved to blocked from the copy with the comment
// the run's own write would have left, no retry is counted, and nothing is
// judged.
func TestAKeptCopyAtBlockedIsTheEndForTheKillAndForRuleThree(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c"}, 2)
	d.start()
	plant := func(builder, runID string, started time.Time) *ticket.Ticket {
		tk := d.file(builder, "blocked, its write failed, "+builder, false, ticket.PriorityNormal)
		rec := d.plantDead(tk, runID, "host-a", started, func(r *ticket.RunRecord) {
			r.Branch, r.VerifiedCommit, r.Pushed = "agent/"+builder+"/"+tk.ID, strings.Repeat("c", 40), true
			r.SessionEnd, r.Outcome = ticket.SessionCap, "error_max_budget_usd"
		})
		if _, err := d.mayor.As(config.ActorSaasy, runID).Transition(context.Background(), tk.ID, []string{ticket.StatusInProgress}, ticket.StatusVerifying, "", rec); err != nil {
			t.Fatal(err)
		}
		if err := d.server.svc.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		// This machine's copy alone says the run ended blocked.
		kept, ended := *rec, d.clock.Now()
		kept.Status, kept.EndedAt = ticket.StatusBlocked, &ended
		keepRecord(t, d.p, &kept)
		return tk
	}
	const killed, overdue = "55555555-4444-4555-8666-000000000011", "55555555-4444-4555-8666-000000000012"
	tb := plant("b", killed, d.clock.Now())
	if rec := d.server.failKilled(&child{Ticket: tb.ID, Builder: "b"}, killed); rec == nil || rec.Status != ticket.StatusBlocked || rec.Failure != nil {
		t.Errorf("the kill's record: %+v\n%s", rec, d.logged.String())
	}
	tc := plant("c", overdue, d.clock.Now().Add(-(10*time.Minute + deadPast + time.Second)))
	d.tick()
	for _, c := range []struct {
		tk    *ticket.Ticket
		runID string
	}{{tb, killed}, {tc, overdue}} {
		got, err := d.server.svc.Store.ReadTicket(c.tk.ID)
		if err != nil || got.Status != ticket.StatusBlocked || got.Retries != 0 {
			t.Fatalf("the ticket of %s: %+v, %v\n%s", c.runID, got, err, d.logged.String())
		}
		if last := got.Comments[len(got.Comments)-1]; last.Run != c.runID || !strings.HasPrefix(last.Text, "Run "+c.runID+" ended blocked on host-a: the session reached a cap of its own (error_max_budget_usd). The branch ") {
			t.Errorf("the comment: %+v", last)
		}
		if ran, err := d.server.svc.Store.ReadRun(c.runID); err != nil || ran.Status != ticket.StatusBlocked || ran.Failure != nil {
			t.Errorf("the run's record: %+v, %v", ran, err)
		}
	}
	if log := d.logged.String(); strings.Contains(log, "judged=") || said(log, "run killed past its bound had ended blocked by its copy", "run="+killed) != 1 ||
		said(log, "a run's own blocked end is recorded from this machine's copy", "run="+overdue) != 1 {
		t.Errorf("the ends were said as:\n%s", log)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Rule 2, a child's end: a child that ends without recording its end, its copy
// in_progress, while a person has moved its ticket on to in_review, is said as
// that, by the ticket's status; nothing is failed or written, and the ticket
// is as the person left it.
func TestAChildsEndWhoseTicketMovedOnIsSaidAndNotFailed(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "moved on by hand", false, ticket.PriorityNormal)
	d.startScripted(tb, "", nil)
	if err := d.mayor.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.SetStatus(t.Context(), tb.ID, ticket.StatusInReview); err != nil {
		t.Fatal(err)
	}
	if err := d.server.svc.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	before, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil {
		t.Fatal(err)
	}
	d.end(tb.ID)
	d.await("the child's end", func() bool { return d.server.children.Count() == 0 })
	log := d.logged.String()
	if said(log, "its ticket has moved on since; nothing is written", "run="+leftRun, "status=in_progress", "ticket_status=in_review") != 1 || strings.Contains(log, "a dead run") || strings.Contains(log, "is not recorded") {
		t.Errorf("the end was not said as a ticket moved on:\n%s", log)
	}
	if got, err := d.server.svc.Store.ReadTicket(tb.ID); err != nil || got.Status != ticket.StatusInReview || got.Version != before.Version {
		t.Errorf("the ticket: %+v, %v", got, err)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}
