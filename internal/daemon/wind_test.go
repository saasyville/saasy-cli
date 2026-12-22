package daemon

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// releaseWatch is a lease store in memory that calls onRelease as the
// lease's release reaches it, before it lands.
type releaseWatch struct {
	*fakeStore
	onRelease func()
}

func (w *releaseWatch) MoveRefAtOrigin(ctx context.Context, ref, to, expect string) error {
	if to == "" && w.onRelease != nil {
		w.onRelease()
	}
	return w.fakeStore.MoveRefAtOrigin(ctx, ref, to, expect)
}

// holdRecords takes the records lock as another saasy process would, so a
// write of the daemon's waits for it; the func returned lets it go.
func holdRecords(t *testing.T, svc *ticket.Service) func() {
	t.Helper()
	f, err := os.OpenFile(svc.Store.Dir+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	letGo := func() { once.Do(func() { f.Close() }) }
	t.Cleanup(letGo)
	return letGo
}

// reaped reports whether the child has been waited for, as the set judges
// it.
func reaped(s *server, c *child) bool {
	s.children.mu.Lock()
	defer s.children.mu.Unlock()
	return c.wait != nil
}

// A stop waits for a killed run's write: a daemon stopped while it writes the
// failure of a child the backstop killed waits for the write before it lets
// go of its lease and ends, so that it never exits with git mid-commit in
// the records. The write is held up here by another writer's lock: while it
// waits the daemon has not ended and the lease is held, and the lease goes
// only once the ticket is failed and its failure judged.
func TestAStopWaitsForAKilledRunsFailureBeforeTheLeaseGoes(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	tk, rec := hungRun(t, p, svc)
	s, clk, logged := daemonOver(t, p, svc)
	var atRelease string
	store := &releaseWatch{fakeStore: newFakeStore(), onRelease: func() {
		if got, err := svc.Store.ReadTicket(tk.ID); err == nil {
			atRelease = got.Status
		}
	}}
	s.lease = &Lease{Store: store, Machine: "host-a", PID: 1, Version: "t", Now: clk.Now, Log: s.log}
	if err := s.lease.Take(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	c, _, _ := launchHung(t, s, logged, tk, rec.Limits.RunTimeout.Std())

	letGo := holdRecords(t, svc)
	clk.Advance(c.Bound + backstopGrace)
	s.backstop()
	clk.Advance(childStopBound)
	s.backstop()
	await(t, logged, "the killed child to be reaped", func() bool { return reaped(s, c) })

	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("the test stops it"))
	wound := make(chan struct{})
	go func() {
		s.wind(ctx, nil, nil, nil)
		close(wound)
	}()
	select {
	case <-wound:
		t.Fatalf("the daemon ended while the killed run's failure waited to be written\n%s", logged.String())
	case <-time.After(500 * time.Millisecond):
	}
	if store.holder(t) == nil {
		t.Fatalf("the lease was released before the failure was written\n%s", logged.String())
	}
	letGo()
	select {
	case <-wound:
	case <-time.After(30 * time.Second):
		t.Fatalf("the daemon did not end once the write could go\n%s", logged.String())
	}
	// The failure, and its judgement after it (killed before a commit was
	// verified, tried again), are both written before the lease goes.
	if atRelease != ticket.StatusReady {
		t.Errorf("the ticket was %q when the lease was released; want ready, failed and then returned\n%s", atRelease, logged.String())
	}
	if store.holder(t) != nil {
		t.Error("the lease was not released")
	}
	log := logged.String()
	i, j, k := strings.Index(log, "its ticket is failed"), strings.Index(log, "returned to ready"), strings.Index(log, "lease released")
	if i < 0 || j < i || k < j {
		t.Errorf("the failure and its retry were not written before the lease went:\n%s", log)
	}
}

// midSession is a daemon stopped while its one child was in its session.
type midSession struct {
	svc    *ticket.Service
	tk     *ticket.Ticket
	s      *server
	store  *releaseWatch
	logged *lockedLog
	// atRelease is the ticket's status as the lease's release reached the
	// store; wound is closed once the daemon has wound down.
	atRelease string
	wound     chan struct{}
}

// stopMidSession stops a daemon (wind) whose one child is a run of hungRun's
// ticket in its session: a stand-in that blocks until the stop signal, then
// waits for record/go, prints its result, and ends failed. When the signal
// comes, the test writes what the run's interrupt path writes: the failure at
// session, stopped, with cause, in the records and in this machine's copy of
// the record (run.attempt.fail). With hold, another writer takes the records
// lock before the stand-in ends, and the func returned lets it go. The
// stand-in sets its trap before it says its run ID, since the stop follows
// the ID, and a signal sent before the trap ends the stand-in with nothing
// noted.
func stopMidSession(t *testing.T, cause string, hold bool) (*midSession, func()) {
	t.Helper()
	p, svc := recordsWithoutGit(t)
	tk, rec := hungRun(t, p, svc)
	s, clk, logged := daemonOver(t, p, svc)
	m := &midSession{svc: svc, tk: tk, s: s, logged: logged, wound: make(chan struct{})}
	m.store = &releaseWatch{fakeStore: newFakeStore(), onRelease: func() {
		if got, err := svc.Store.ReadTicket(tk.ID); err == nil {
			m.atRelease = got.Status
		}
	}}
	s.lease = &Lease{Store: m.store, Machine: "host-a", PID: 1, Version: "t", Now: clk.Now, Log: s.log}
	if err := s.lease.Take(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	record := t.TempDir()
	result := `{"run_id": "` + backstopRun + `", "ticket": "` + tk.ID + `", "status": "failed"}`
	if err := os.WriteFile(filepath.Join(record, "result"), []byte(result+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
trap 'echo term > "` + record + `/term"; while [ ! -f "` + record + `/go" ]; do sleep 0.05; done; cat "` + record + `/result"; exit 1' TERM
echo "run ` + backstopRun + `"
while true; do sleep 0.05; done
`
	program := filepath.Join(t.TempDir(), "saasy")
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &child{Ticket: tk.ID, Builder: tk.To, Version: tk.Version, Started: s.now(), Bound: rec.Limits.RunTimeout.Std()}
	if err := s.children.launch(program, c, nil, nil, nil, t.TempDir(), s.log, s.ended); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-c.PID, syscall.SIGKILL) })
	await(t, logged, "the child's run ID", func() bool { return c.RunID() == backstopRun })

	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("the test stops it"))
	go func() {
		s.wind(ctx, nil, nil, nil)
		close(m.wound)
	}()
	await(t, logged, "the stop signal", func() bool {
		_, err := os.Stat(filepath.Join(record, "term"))
		return err == nil
	})
	why := map[string]string{ticket.CauseInterrupt: "the run was interrupted", ticket.CauseTimeLimit: "the run's time limit of 10m0s passed"}[cause]
	ended := clk.Now()
	rec.Failure = &ticket.RunFailure{Stage: run.StageSession, Reason: why + ". claude code session " + backstopRun + " was cancelled", Cause: cause}
	rec.Stopped, rec.EndedAt = true, &ended
	own := svc.As(config.ActorSaasy, backstopRun)
	if _, err := own.Transition(t.Context(), tk.ID, []string{ticket.StatusInProgress}, ticket.StatusFailed, "Run "+backstopRun+" failed at session on host-a: "+rec.Failure.Reason, rec); err != nil {
		t.Fatal(err)
	}
	keepRecord(t, p, rec)
	letGo := func() {}
	if hold {
		letGo = holdRecords(t, svc)
	}
	if err := os.WriteFile(filepath.Join(record, "go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return m, letGo
}

// wait waits for the daemon to wind down.
func (m *midSession) wait(t *testing.T) {
	t.Helper()
	select {
	case <-m.wound:
	case <-time.After(30 * time.Second):
		t.Fatalf("the daemon did not wind down\n%s", m.logged.String())
	}
}

// The stop's release of the lease runs on a context whose deadline is three
// minutes after the call, the context the daemon ran under being done: the
// store's delete fails under a done context (deleteWatch), so a release still
// tied to the daemon's leaves the lease where it was.
func TestTheStopsReleaseHasThreeMinutes(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	store := &deleteWatch{fakeStore: newFakeStore()}
	s.lease = newLease(store, "host-a", clk)
	if err := s.lease.Take(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("the test stops it"))
	before := time.Now()
	s.wind(ctx, nil, nil, nil)
	after := time.Now()
	if len(store.deadlines) != 1 || store.ref != "" {
		t.Fatalf("the stop made %d deletes of the lease, its ref left at %q\n%s", len(store.deadlines), store.ref, logged.String())
	}
	if d := store.deadlines[0]; d.Before(before.Add(3*time.Minute)) || d.After(after.Add(3*time.Minute)) {
		t.Errorf("the release's deadline is %s after the call, want three minutes", d.Sub(before))
	}
}

// A stop mid-session holds nothing: a daemon stopped while a child's
// session is going interrupts the run, which records its failure at session
// with failure.cause interrupt; that is no fault of the ticket's nor the
// vendor's, so the ticket is returned to ready, retry 1, with no vendor hold,
// before the lease goes. A restart no longer leaves the ticket failed for the
// Chief.
func TestADaemonStoppedMidSessionReturnsTheTicketWithNoHold(t *testing.T) {
	m, _ := stopMidSession(t, ticket.CauseInterrupt, false)
	m.wait(t)
	got, err := m.svc.Store.ReadTicket(m.tk.ID)
	if err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Fatalf("the ticket after the stop: %+v, %v\n%s", got, err, m.logged.String())
	}
	if c := got.Comments[len(got.Comments)-1]; c.Run != backstopRun || !strings.HasPrefix(c.Text, "retry 1 of 2 after run "+backstopRun+" failed at session: the run was interrupted") || !strings.HasSuffix(c.Text, "(returned to ready)") {
		t.Errorf("the retry's comment: %+v", c)
	}
	if m.s.heldFor(config.ServerAnthropic, "") || strings.Contains(m.logged.String(), "the hold on a") {
		t.Errorf("an interrupt started the vendor hold:\n%s", m.logged.String())
	}
	if m.atRelease != ticket.StatusReady || m.store.holder(t) != nil {
		t.Errorf("the ticket was %q when the lease was released, and the lease is %+v", m.atRelease, m.store.holder(t))
	}
}

// A child the stop kills after its bound gets no failure written: killed by
// the stop and not by the backstop, its end is a dead run's while the daemon
// stops, so its ticket and its run's record stay as the run left them, for the
// next start.
func TestAChildTheStopKillsGetsNoFailureWritten(t *testing.T) {
	was := childStopBound
	childStopBound = 300 * time.Millisecond
	t.Cleanup(func() { childStopBound = was })
	p, svc := recordsWithoutGit(t)
	tk, _ := hungRun(t, p, svc)
	s, clk, logged := daemonOver(t, p, svc)
	s.lease = &Lease{Store: newFakeStore(), Machine: "host-a", PID: 1, Version: "t", Now: clk.Now, Log: s.log}
	if err := s.lease.Take(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	c, _, _ := launchHung(t, s, logged, tk, 10*time.Minute)
	before, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	ran, err := os.ReadFile(svc.Store.RunPath(backstopRun))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("the test stops it"))
	s.wind(ctx, nil, nil, nil)
	select {
	case <-c.ended:
	default:
		t.Fatalf("the daemon ended before the killed child's end was handled\n%s", logged.String())
	}
	log := logged.String()
	if !strings.Contains(log, "runs still going after the bound are killed") || countLines(log, "while the daemon stops; its ticket is left where the run left it", "run="+backstopRun) != 1 || strings.Contains(log, "is failed") {
		t.Errorf("the child the stop killed:\n%s", log)
	}
	if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Status != ticket.StatusInProgress || got.Version != before.Version {
		t.Errorf("the ticket was written: %+v, %v", got, err)
	}
	if now, err := os.ReadFile(svc.Store.RunPath(backstopRun)); err != nil || string(now) != string(ran) {
		t.Errorf("the run's record was written: %v\n%s", err, now)
	}
}

// After its kill of what is still going past its bound, the stop waits ten
// seconds for the ends, then writes its holds empty, then releases the lease,
// in that order. Here the bound is shortened to a fifth of a second and the
// wait to two seconds, and the end of the child it killed does not come
// within the wait: a process in a group of its own holds the child's standard
// output open. The lease is released the bound and the wait after the stop
// began or later, and before the bound and twice the wait.
func TestAfterItsKillTheStopWaitsThenWritesTheHoldsThenReleasesTheLease(t *testing.T) {
	if killedWait != 10*time.Second {
		t.Errorf("the stop waits %s after its kill, want ten seconds", killedWait)
	}
	const bound, wait = 200 * time.Millisecond, 2 * time.Second
	wasBound, wasWait := childStopBound, killedWait
	childStopBound, killedWait = bound, wait
	t.Cleanup(func() { childStopBound, killedWait = wasBound, wasWait })
	p := config.Paths{Root: t.TempDir()}
	s, clk, logged := daemonOver(t, p, nil)
	if err := os.MkdirAll(filepath.Dir(p.Holds("p")), 0o755); err != nil {
		t.Fatal(err)
	}
	planted := HoldsWritten{At: clk.Now(), PID: os.Getpid(), Holds: []Hold{{Server: config.ServerAnthropic, Kind: HoldTrouble, Reason: "the server's passing trouble"}}}
	if err := writeHolds(p.Holds("p"), planted); err != nil {
		t.Fatal(err)
	}
	var released time.Time
	var atRelease HoldsWritten
	store := &releaseWatch{fakeStore: newFakeStore(), onRelease: func() {
		released = time.Now()
		atRelease, _ = ReadHolds(p, "p")
	}}
	s.lease = &Lease{Store: store, Machine: "host-a", PID: 1, Version: "t", Now: clk.Now, Log: s.log}
	if err := s.lease.Take(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	// The holder writes its number once it is in a group of its own, and
	// after the child's trap is set, so that the stop signal reaches neither.
	record := t.TempDir()
	script := `#!/bin/sh
trap '' TERM
perl -e 'setpgrp(0, 0); open(my $f, ">", "$ARGV[0].new") or die; print $f $$; close $f; rename("$ARGV[0].new", $ARGV[0]) or die; sleep 300' '` + filepath.Join(record, "holder") + `' &
while true; do sleep 0.1; done
`
	program := filepath.Join(t.TempDir(), "saasy")
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &child{Ticket: "ex-3f9a1c2", Builder: "b", Started: s.now(), Bound: time.Hour}
	if err := s.children.launch(program, c, nil, nil, nil, t.TempDir(), s.log, s.ended); err != nil {
		t.Fatal(err)
	}
	holder := 0
	await(t, logged, "the process that holds the child's output", func() bool {
		raw, err := os.ReadFile(filepath.Join(record, "holder"))
		holder, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		return err == nil && holder > 1
	})
	t.Cleanup(func() {
		_ = syscall.Kill(-c.PID, syscall.SIGKILL)
		_ = syscall.Kill(-holder, syscall.SIGKILL)
		<-c.ended
	})

	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("the test stops it"))
	start := time.Now()
	wound := make(chan struct{})
	go func() {
		s.wind(ctx, nil, nil, nil)
		close(wound)
	}()
	await(t, logged, "the kill after the stop's bound", func() bool {
		return strings.Contains(logged.String(), "runs still going after the bound are killed")
	})
	if during, err := ReadHolds(p, "p"); err != nil || len(during.Holds) != 1 {
		t.Errorf("the holds were written in the wait after the kill: %+v, %v", during, err)
	}
	select {
	case <-wound:
	case <-time.After(30 * time.Second):
		t.Fatalf("the daemon did not wind down\n%s", logged.String())
	}
	switch waited := released.Sub(start); {
	case waited < bound+wait:
		t.Errorf("the lease was released %s after the stop began, before its bound and the wait after its kill", waited)
	case waited >= bound+2*wait:
		t.Errorf("the lease was released %s after the stop began, past its bound and twice the wait after its kill", waited)
	}
	if len(atRelease.Holds) != 0 {
		t.Errorf("the holds as the lease's release reached the store: %+v, want them written empty", atRelease)
	}
	select {
	case <-c.ended:
		t.Error("the killed child's end came within the wait, which shows no bound")
	default:
	}
	log := logged.String()
	if killed, gone := strings.Index(log, "runs still going after the bound are killed"), strings.Index(log, "lease released"); killed < 0 || gone < killed {
		t.Errorf("the lease went before the kill:\n%s", log)
	}
}

// A run stopped by its time limit waits: the same stop when the run's own time
// limit had passed first records failure.cause time_limit, which is the
// work's: the ticket waits for the Chief, failed, and nothing is retried.
func TestARunStoppedByItsTimeLimitWaitsForTheChief(t *testing.T) {
	m, _ := stopMidSession(t, ticket.CauseTimeLimit, false)
	m.wait(t)
	got, err := m.svc.Store.ReadTicket(m.tk.ID)
	if err != nil || got.Status != ticket.StatusFailed || got.Retries != 0 || len(got.Comments) != 1 {
		t.Fatalf("the ticket after the stop: %+v, %v\n%s", got, err, m.logged.String())
	}
	if !strings.Contains(m.logged.String(), "the ticket waits for the Chief") || m.s.heldFor(config.ServerAnthropic, "") {
		t.Errorf("the wait was not said, or a hold started:\n%s", m.logged.String())
	}
}

// A stop waits for the retry's write too: the stop's wait for its children
// covers the retry's write at a child's end as it covers a killed child's
// failure: the bound counts every records write a child's end makes, the
// retry's (retryTimeout) among them, past the bound it had before (eleven
// minutes, which an eleven-minute wait cannot show here). Held up by
// another writer's lock, the retry is waited for: the daemon has not ended
// and the lease is held until the retry is written, and then it goes.
func TestAStopWaitsForTheRetrysWriteBeforeTheLeaseGoes(t *testing.T) {
	ownEnd := 20*time.Second + 5*time.Minute + 5*time.Minute // the session's stop grace, the bridge call, the run's failure
	if want := ownEnd + retryTimeout; childStopBound < want {
		t.Errorf("the stop bound is %s, under the %s a child's end can take with the retry's write", childStopBound, want)
	}
	m, letGo := stopMidSession(t, ticket.CauseInterrupt, true)
	select {
	case <-m.wound:
		t.Fatalf("the daemon ended while the retry waited to be written\n%s", m.logged.String())
	case <-time.After(500 * time.Millisecond):
	}
	if m.store.holder(t) == nil || strings.Contains(m.logged.String(), "returned to ready") {
		t.Fatalf("the lease was released, or the retry written, while the records were held\n%s", m.logged.String())
	}
	letGo()
	m.wait(t)
	if m.atRelease != ticket.StatusReady || m.store.holder(t) != nil {
		t.Errorf("the ticket was %q when the lease was released, and the lease is %+v", m.atRelease, m.store.holder(t))
	}
	log := m.logged.String()
	if i, j := strings.Index(log, "returned to ready"), strings.Index(log, "lease released"); i < 0 || j < i {
		t.Errorf("the retry was not written before the lease went:\n%s", log)
	}
}

// The backstop outlives a lost lease: after it the daemon goes on ticking
// while its runs go, so the backstop still signals a run past its bound, kills
// it after the stop bound, and records its failure. Those ticks renew nothing
// and dispatch nothing (the control: a tick while the lease was held went on
// to the charter), and the daemon ends once the run has.
func TestAfterALostLeaseTheBackstopStillHoldsTheRuns(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	tk, rec := hungRun(t, p, svc)
	s, clk, logged := daemonOver(t, p, svc)
	ctx := t.Context()
	store := newFakeStore()
	s.lease = newLease(store, "host-a", clk)
	s.lease.Log = s.log
	if err := s.lease.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	c, record, _ := launchHung(t, s, logged, tk, rec.Limits.RunTimeout.Std())
	// A ticket of another Builder's, which a tick that dispatches would go
	// on to the charter for; this root has none, which the tick says.
	s.cap = 2
	svc.Builders = append(svc.Builders, "c")
	if _, err := svc.Create(ctx, ticket.Ticket{To: "c", Title: "would be picked"}); err != nil {
		t.Fatal(err)
	}
	if err := s.tick(ctx); err != nil || s.charterSaid == "" {
		t.Fatalf("the control: a tick with the lease held: %v, charter %q\n%s", err, s.charterSaid, logged.String())
	}
	s.charterSaid = ""

	// The other machine takes the lease; this machine's next renewal loses it.
	store.plant(t, LeaseBlob{SchemaVersion: LeaseSchemaVersion, Machine: "host-b", PID: 9, Epoch: 2, TakenAt: clk.Now(), ExpiresAt: clk.Now().Add(LeaseFor)})
	clk.Advance(RenewEvery)
	lost := s.tick(ctx)
	if !errors.Is(lost, ErrLeaseLost) {
		t.Fatalf("the renewal after the take: %v", lost)
	}
	store.mu.Lock()
	moves := store.moves
	store.mu.Unlock()

	ticks, ticked := make(chan time.Time), make(chan struct{})
	tick := func() error {
		err := s.tick(ctx)
		ticked <- struct{}{}
		return err
	}
	wound := make(chan struct{})
	go func() {
		s.wind(ctx, lost, ticks, tick)
		close(wound)
	}()
	send := func(what string) {
		t.Helper()
		select {
		case ticks <- clk.Now():
			<-ticked
		case <-wound:
			t.Fatalf("the daemon ended before the tick %s\n%s", what, logged.String())
		case <-time.After(10 * time.Second):
			t.Fatalf("the daemon did not tick %s, after its lease was lost\n%s", what, logged.String())
		}
	}
	clk.Advance(c.Bound + backstopGrace)
	send("past the bound")
	await(t, logged, "the stop signal", func() bool {
		raw, _ := os.ReadFile(filepath.Join(record, "term"))
		return len(raw) > 0
	})
	clk.Advance(childStopBound)
	send("past the stop bound")
	select {
	case <-wound:
	case <-time.After(30 * time.Second):
		t.Fatalf("the daemon did not end once its run had\n%s", logged.String())
	}

	// Failed, and judged: a run killed before a commit was verified is tried
	// again, which the lease's holder picks.
	got, err := svc.Store.ReadTicket(tk.ID)
	if err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Fatalf("the ticket: %+v, %v\n%s", got, err, logged.String())
	}
	ran, err := svc.Store.ReadRun(backstopRun)
	if err != nil || ran.Failure == nil || ran.Failure.Stage != run.StageRun || !strings.Contains(ran.Failure.Reason, "killed") {
		t.Errorf("the run's record: %+v, %v", ran, err)
	}
	log := logged.String()
	for _, want := range []string{"held to their bounds", "run still going past its bound", "is killed, with its session", "its ticket is failed"} {
		if !strings.Contains(log, want) {
			t.Errorf("want %q in the log:\n%s", want, log)
		}
	}
	if s.charterSaid != "" {
		t.Errorf("a tick after the lost lease dispatched: %s", s.charterSaid)
	}
	store.mu.Lock()
	after := store.moves
	store.mu.Unlock()
	if h := store.holder(t); after != moves || h == nil || h.Machine != "host-b" {
		t.Errorf("the lease moved after it was lost: %d moves, holder %+v", after-moves, h)
	}
	if s.children.Count() != 0 {
		t.Error("a child is still in the set")
	}
}

// A run's own end stands: a child that ended by itself in the moment the
// backstop killed it recorded its own end, and is said as such, never as a
// failure that could not be recorded, and nothing is written over its ticket:
// one that printed its result, and one whose result never reached the daemon
// though its own write had moved the ticket on.
func TestARunThatEndedItselfAsItWasKilledRecordedItsOwnEnd(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	tk, rec := hungRun(t, p, svc)
	// The run's own end: its pull request opened, its ticket in review.
	own := svc.As(config.ActorSaasy, backstopRun)
	moved, err := own.Transition(t.Context(), tk.ID, []string{ticket.StatusInProgress}, ticket.StatusInReview, "", rec)
	if err != nil {
		t.Fatal(err)
	}
	s, _, logged := daemonOver(t, p, svc)

	s.ended(&child{Ticket: tk.ID, Builder: "b", runID: backstopRun, killed: true,
		result: &run.Result{RunID: backstopRun, Ticket: tk.ID, Status: ticket.StatusInReview, PRURL: "https://example.invalid/pr/7"}})
	log := logged.String()
	if !strings.Contains(log, "run ended by itself as the backstop killed it, and recorded its own end") || !strings.Contains(log, "pr=https://example.invalid/pr/7") {
		t.Errorf("a killed child that printed its result:\n%s", log)
	}

	s.ended(&child{Ticket: tk.ID, Builder: "b", runID: backstopRun, killed: true})
	log = logged.String()
	if !strings.Contains(log, "run killed past its bound had recorded its own end; nothing more is written") || !strings.Contains(log, "status=in_review") {
		t.Errorf("a killed child whose result was lost, its ticket moved on:\n%s", log)
	}
	if strings.Contains(log, "could not be") {
		t.Errorf("an end the run recorded was said as one that could not be:\n%s", log)
	}
	if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Status != ticket.StatusInReview || got.Version != moved.Version {
		t.Errorf("the ticket was written over: %+v, %v", got, err)
	}
}

// No signal goes to a reaped child: the backstop, the stop, and the kill
// send nothing to a child that has been reaped though it is still in the set
// while its end is handled: its process group's ID may be somebody else's by
// then, as the stand-in group here is. The control: the same child not yet
// reaped gets the signal.
func TestNoSignalGoesToAReapedChild(t *testing.T) {
	s, clk, logged := daemonOver(t, config.Paths{Root: t.TempDir()}, nil)
	dir := t.TempDir()
	term, ready := filepath.Join(dir, "term"), filepath.Join(dir, "ready")
	// The shell says it is ready once its trap is set: the control's signal
	// sent before the trap would end it with nothing noted.
	other := exec.Command("/bin/sh", "-c", `trap 'echo term >> "$0"' TERM; : > "$1"; while true; do sleep 0.1; done`, term, ready)
	other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		_ = other.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = syscall.Kill(-other.Process.Pid, syscall.SIGKILL)
		<-exited
	})
	termed := func() bool {
		raw, _ := os.ReadFile(term)
		return len(raw) > 0
	}
	await(t, logged, "the shell's trap", func() bool {
		_, err := os.Stat(ready)
		return err == nil
	})

	c := &child{Ticket: "sv-1", Builder: "b", PID: other.Process.Pid, Started: clk.Now(), Bound: time.Minute, ended: make(chan struct{})}
	s.children.add(c)
	s.children.mu.Lock()
	c.wait = &os.ProcessState{}
	s.children.mu.Unlock()
	clk.Advance(time.Minute + backstopGrace)
	s.backstop()
	s.children.signal(syscall.SIGTERM)
	c.mu.Lock()
	c.stopped = clk.Now().Add(-childStopBound)
	c.mu.Unlock()
	s.backstop()
	s.children.KillAll()
	time.Sleep(300 * time.Millisecond)
	select {
	case <-exited:
		t.Fatal("a reaped child's group was killed")
	default:
	}
	if termed() || strings.Contains(logged.String(), "past its bound") || strings.Contains(logged.String(), "is killed") {
		t.Fatalf("a reaped child's group was signalled:\n%s", logged.String())
	}

	s.children.mu.Lock()
	c.wait = nil
	s.children.mu.Unlock()
	c.mu.Lock()
	c.stopped = time.Time{}
	c.mu.Unlock()
	s.backstop()
	await(t, logged, "the stop signal to a child not yet reaped", termed)
}

// A line over the daemon's line bound drops itself and nothing after it. Long
// lines before the run ID and before the result are skipped and both are read;
// a long line on standard error is skipped and the line after it is the
// child's last word; a long line inside the result leaves no result, as
// before.
func TestALongLineDropsItselfAndNothingAfterIt(t *testing.T) {
	logged := &lockedLog{}
	log := slog.New(slog.NewTextHandler(logged, nil))
	long := strings.Repeat("x", maxChildLine+10)
	result := "{\n  \"run_id\": \"" + backstopRun + "\",\n  \"ticket\": \"sv-1\",\n  \"status\": \"in_review\",\n  \"pr_url\": \"https://example.invalid/pr/7\"\n}\n"

	c := &child{Ticket: "sv-1"}
	c.readStdout(strings.NewReader(long+"\nrun "+backstopRun+"\n"+long+"\n"+result), log)
	if c.RunID() != backstopRun || c.result == nil || c.result.PRURL != "https://example.invalid/pr/7" {
		t.Errorf("after long lines: run %q, result %+v", c.RunID(), c.result)
	}
	if n := strings.Count(logged.String(), "longer than the daemon reads on its standard output"); n != 2 {
		t.Errorf("the long lines were said %d times:\n%s", n, logged.String())
	}

	c = &child{Ticket: "sv-1"}
	c.readStderr(strings.NewReader("first\n"+long+"\nerror: the last word\n"), log)
	if c.lastErr != "error: the last word" || !strings.Contains(logged.String(), "longer than the daemon reads on its standard error") {
		t.Errorf("the last word after a long line: %q\n%s", c.lastErr, logged.String())
	}

	inside := strings.Replace(result, "https://example.invalid/pr/7", "https://example.invalid/"+long, 1)
	c = &child{Ticket: "sv-1"}
	c.readStdout(strings.NewReader("run "+backstopRun+"\n"+inside), log)
	if c.RunID() != backstopRun || c.result != nil {
		t.Errorf("a long line inside the result: run %q, result %+v", c.RunID(), c.result)
	}
}
