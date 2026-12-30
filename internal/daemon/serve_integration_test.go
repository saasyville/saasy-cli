//go:build integration

package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/servelock"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// machineRoot is one machine's config root with the project's records
// cloned at their place, and its config holding the account testutil's
// Builders name, whose secret the tests' daemons hold (claudeSecrets).
func machineRoot(t *testing.T, remote string) config.Paths {
	t.Helper()
	p := config.Paths{Root: t.TempDir()}
	if err := os.MkdirAll(p.Project("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {testutil.ClaudeAccountName: {Kind: config.AccountAPIKey, Secret: testutil.ClaudeSecret}}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Clone(t.Context(), remote, p.Records("p")); err != nil {
		t.Fatal(err)
	}
	return p
}

// syncBuffer is a log sink the test reads while the daemon's goroutine
// writes it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

// ticker hands the daemon its ticks and waits for each to be handled, so
// that what the test reads after a tick is what the tick left.
type ticker struct {
	ticks chan time.Time
	done  chan struct{}
}

func newTicker() *ticker {
	return &ticker{ticks: make(chan time.Time), done: make(chan struct{}, 64)}
}

func (tk *ticker) tick(t *testing.T, now time.Time) {
	t.Helper()
	tk.ticks <- now
	select {
	case <-tk.done:
	case <-time.After(time.Minute):
		t.Fatal("the tick was not handled")
	}
}

// The daemon starts in order, holds the serve lock, takes the lease, ticks,
// and on a stop releases the lease and the lock; a second serve on the machine
// refuses while the first runs; a renewal that loses ends the daemon; a stale
// program file is said once.
func TestServeTakesHoldsAndReleases(t *testing.T) {
	remote := recordsRemote(t)
	p := machineRoot(t, remote)
	proj := config.Project{RecordsRemote: remote}
	program := filepath.Join(t.TempDir(), "saasy")
	if err := os.WriteFile(program, []byte("one"), 0o755); err != nil {
		t.Fatal(err)
	}
	prog, err := rememberProgram(program)
	if err != nil {
		t.Fatal(err)
	}
	logged := &syncBuffer{}
	log := slog.New(slog.NewTextHandler(logged, nil))
	c := newClock()
	tk := newTicker()
	ready := make(chan struct{})
	pinChecked := false
	opts := Options{
		Paths: p, Project: "p", Proj: proj, Version: "t", Machine: "host-a",
		VerifyPin: func() error { pinChecked = true; return nil },
		Program:   prog, Log: log, Now: c.Now, Ticks: tk.ticks,
		Ready:     func() { close(ready) },
		afterTick: func() { tk.done <- struct{}{} },
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, opts) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("serve ended before it was ready: %v", err)
	case <-time.After(time.Minute):
		t.Fatal("serve did not become ready")
	}
	<-tk.done // the first tick
	if !pinChecked {
		t.Error("the pin was not checked")
	}
	reader := machineClone(t, remote, "host-b")
	if st, err := ReadLeaseStatus(context.Background(), reader, c.Now()); err != nil || !st.Held || st.Holder.Machine != "host-a" || st.Holder.PID != os.Getpid() {
		t.Errorf("the lease while serving: %+v, %v", st, err)
	}

	// A second serve on this machine, for the same project, refuses on the
	// lock before it touches the lease.
	err = Serve(context.Background(), Options{Paths: p, Project: "p", Proj: proj, VerifyPin: func() error { return nil }, Program: prog, Log: log})
	if err == nil || !strings.Contains(err.Error(), "already running on this machine") {
		t.Errorf("a second serve: %v", err)
	}

	// A tick with nothing due does nothing; one past RenewEvery renews.
	tk.tick(t, c.Now())
	c.Advance(RenewEvery)
	tk.tick(t, c.Now())
	if st, _ := ReadLeaseStatus(context.Background(), reader, c.Now()); !st.Holder.ExpiresAt.Equal(c.Now().Add(LeaseFor)) {
		t.Errorf("after a renewal the lease runs until %s, want %s", st.Holder.ExpiresAt, c.Now().Add(LeaseFor))
	}

	// The program file changes: said once, not every tick.
	if err := os.WriteFile(program, []byte("two"), 0o755); err != nil {
		t.Fatal(err)
	}
	tk.tick(t, c.Now())
	tk.tick(t, c.Now())
	tk.tick(t, c.Now())
	if n := strings.Count(logged.String(), "not the one this daemon started from"); n != 1 {
		t.Errorf("the stale program was said %d times:\n%s", n, logged.String())
	}

	// A clean stop: the lease is released, and the lock is free.
	cancel(errors.New("the test stops it"))
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve ended with: %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("serve did not stop")
	}
	if st, err := ReadLeaseStatus(context.Background(), reader, c.Now()); err != nil || st.Held {
		t.Errorf("the lease after the stop: %+v, %v", st, err)
	}
	release, err := servelock.Acquire(p, "p")
	if err != nil {
		t.Errorf("the serve lock after the stop: %v", err)
	} else {
		release()
	}
	if !strings.Contains(logged.String(), "lease released") || !strings.Contains(logged.String(), "the test stops it") {
		t.Errorf("the log:\n%s", logged.String())
	}

	// Lost: another machine takes the lease past expiry; the daemon's next
	// renewal is rejected and Serve returns saying so, leaving the other's
	// lease alone.
	logged.Reset()
	tk = newTicker()
	ready = make(chan struct{})
	opts.Ticks, opts.Ready, opts.afterTick = tk.ticks, func() { close(ready) }, func() { tk.done <- struct{}{} }
	ctx, cancel = context.WithCancelCause(context.Background())
	defer cancel(nil)
	go func() { done <- Serve(ctx, opts) }()
	<-ready
	<-tk.done
	cOther := newClock()
	cOther.Advance(c.Now().Sub(newClock().Now()) + LeaseFor)
	other := &Lease{Store: reader, Machine: "host-b", PID: 9, Version: "t", Now: cOther.Now}
	if err := other.Take(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	c.Advance(RenewEvery)
	tk.ticks <- c.Now()
	select {
	case err := <-done:
		if !errors.Is(err, ErrLeaseLost) {
			t.Errorf("serve ended with: %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("serve did not end after losing the lease")
	}
	if st, _ := ReadLeaseStatus(context.Background(), reader, cOther.Now()); !st.Held || st.Holder.Machine != "host-b" {
		t.Errorf("the lease after host-a lost it: %+v", st)
	}
	testutil.RequireGit(t)
}

// Past the lease's expiry with no renewal landed, the daemon dispatches
// nothing and says so once; when a renewal lands again, it dispatches again.
// The remote is moved away and back under the daemon.
func TestServeSuspendsPastExpiryAndResumes(t *testing.T) {
	remote := recordsRemote(t)
	p := machineRoot(t, remote)
	proj := config.Project{RecordsRemote: remote}
	prog, err := rememberProgram(filepath.Join(p.Root, "config.toml"))
	if err != nil {
		if err := os.WriteFile(filepath.Join(p.Root, "config.toml"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if prog, err = rememberProgram(filepath.Join(p.Root, "config.toml")); err != nil {
			t.Fatal(err)
		}
	}
	logged := &syncBuffer{}
	log := slog.New(slog.NewTextHandler(logged, nil))
	c := newClock()
	tk := newTicker()
	ready := make(chan struct{})
	leases := make(chan *Lease, 1)
	opts := Options{
		Paths: p, Project: "p", Proj: proj, Version: "t", Machine: "host-a",
		VerifyPin: func() error { return nil }, Program: prog, Log: log, Now: c.Now, Ticks: tk.ticks,
		Ready:     func() { close(ready) },
		leaseSet:  func(l *Lease) { leases <- l },
		afterTick: func() { tk.done <- struct{}{} },
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, opts) }()
	<-ready
	<-tk.done
	state := <-leases

	// The remote goes away; the renewals fail; past the expiry nothing is
	// dispatched, said once over several ticks.
	if err := os.Rename(remote, remote+".away"); err != nil {
		t.Fatal(err)
	}
	c.Advance(RenewEvery)
	tk.tick(t, c.Now())
	c.Advance(LeaseFor)
	for i := 0; i < 3; i++ {
		tk.tick(t, c.Now())
	}
	if state.Dispatching() {
		t.Error("dispatching with the lease run out and the remote gone")
	}
	if n := strings.Count(logged.String(), "dispatching nothing until one lands"); n != 1 {
		t.Errorf("the suspension was said %d times:\n%s", n, logged.String())
	}
	// Back: the next renewal lands and the daemon dispatches again.
	if err := os.Rename(remote+".away", remote); err != nil {
		t.Fatal(err)
	}
	tk.tick(t, c.Now())
	if !state.Dispatching() || !strings.Contains(logged.String(), "dispatching again") {
		t.Errorf("after the remote came back: dispatching %v\n%s", state.Dispatching(), logged.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// What refuses the daemon's start before the lock and the lease are
// touched.
func TestServeRefusesBeforeItTakesAnything(t *testing.T) {
	remote := recordsRemote(t)
	p := machineRoot(t, remote)
	proj := config.Project{RecordsRemote: remote}
	ctx := context.Background()
	reader := machineClone(t, remote, "host-b")
	untouched := func(t *testing.T) {
		t.Helper()
		if st, _ := ReadLeaseStatus(ctx, reader, time.Now()); st.Held {
			t.Error("the lease was taken")
		}
		if _, err := os.Lstat(p.ServeLock("p")); err == nil {
			t.Error("the serve lock was made")
		}
	}
	err := Serve(ctx, Options{Paths: p, Project: "p", Proj: proj})
	if err == nil || !strings.Contains(err.Error(), "no check of the pinned tools") {
		t.Errorf("no pin check: %v", err)
	}
	untouched(t)
	err = Serve(ctx, Options{Paths: p, Project: "p", Proj: proj, VerifyPin: func() error { return errors.New("the pinned vendor CLI changed") }})
	if err == nil || !strings.Contains(err.Error(), "the pinned vendor CLI changed") {
		t.Errorf("a pin that fails: %v", err)
	}
	untouched(t)
	// A records folder that is not what saasy runs git in: refused after the
	// lock, before the lease.
	if err := os.WriteFile(filepath.Join(p.Records("p"), ".git", "config"), []byte("[core]\n\tfsmonitor = /tmp/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = Serve(ctx, Options{Paths: p, Project: "p", Proj: proj, VerifyPin: func() error { return nil }})
	var oe *vcs.OwnConfigError
	if !errors.As(err, &oe) {
		t.Errorf("a planted records config: %v", err)
	}
	if st, _ := ReadLeaseStatus(ctx, reader, time.Now()); st.Held {
		t.Error("the lease was taken from a refused records folder")
	}
}

// untouched fails t where the start made the serve lock or took the lease.
func untouched(t *testing.T, p config.Paths, reader *vcs.Repo) {
	t.Helper()
	if st, _ := ReadLeaseStatus(t.Context(), reader, time.Now()); st.Held {
		t.Error("the lease was taken")
	}
	if _, err := os.Lstat(p.ServeLock("p")); err == nil {
		t.Error("the serve lock was made")
	}
}

// Where git's version cannot be read, the start refuses before anything else:
// the pin is not checked, and neither the serve lock nor the lease is taken.
func TestAStartThatCannotReadGitsVersionTakesNothing(t *testing.T) {
	remote := recordsRemote(t)
	p := machineRoot(t, remote)
	reader := machineClone(t, remote, "host-b")
	// The stand-in's own error, its text the stand-in's: the start's refusal
	// is held by its value.
	unread := errors.New("git version: exec: \"git\": executable file not found")
	was := readGitVersion
	readGitVersion = func(context.Context) (string, error) { return "", unread }
	t.Cleanup(func() { readGitVersion = was })
	checked := false
	err := Serve(t.Context(), Options{Paths: p, Project: "p", Proj: config.Project{RecordsRemote: remote}, VerifyPin: func() error { checked = true; return nil }})
	if !errors.Is(err, unread) {
		t.Errorf("a start with git's version unread: %v", err)
	}
	if checked {
		t.Error("the pin was checked before git's version")
	}
	untouched(t, p, reader)
}

// Where the daemon's own program file cannot be found or hashed, the start
// refuses before the serve lock, and takes no lease.
func TestAStartThatCannotReadItsProgramFileTakesNoLock(t *testing.T) {
	remote := recordsRemote(t)
	p := machineRoot(t, remote)
	reader := machineClone(t, remote, "host-b")
	was := readProgram
	t.Cleanup(func() { readProgram = was })
	// Not found is the stand-in's own error, its text the stand-in's, and the
	// refusal is held by its value; not hashed is the real read's, by its text.
	notFound := errors.New("finding saasy's own program file: the executable's path is not known")
	for name, c := range map[string]struct {
		read    func() (Program, error)
		refused func(error) bool
	}{
		"not found": {
			read:    func() (Program, error) { return Program{}, notFound },
			refused: func(err error) bool { return errors.Is(err, notFound) },
		},
		"not hashed": {
			read:    func() (Program, error) { return rememberProgram(filepath.Join(t.TempDir(), "gone")) },
			refused: func(err error) bool { return err != nil && strings.Contains(err.Error(), "saasy's own program file") },
		},
	} {
		readProgram = c.read
		err := Serve(t.Context(), Options{Paths: p, Project: "p", Proj: config.Project{RecordsRemote: remote}, VerifyPin: func() error { return nil }})
		if !c.refused(err) {
			t.Errorf("a program file %s: %v", name, err)
		}
		untouched(t, p, reader)
	}
}

// holdsWatch is a log sink that keeps, beside each line, what the project's
// holds file held as the line was written: the process that wrote it, how
// many holds, and how many Builders passed over and problems beside them.
type holdsWatch struct {
	p    config.Paths
	next *syncBuffer
	mu   sync.Mutex
	said []heldAt
}

type heldAt struct {
	line             string
	pid, holds, view int
}

func (w *holdsWatch) Write(b []byte) (int, error) {
	h, _ := ReadHolds(w.p, "p")
	w.mu.Lock()
	w.said = append(w.said, heldAt{string(b), h.PID, len(h.Holds), len(h.PassedOver) + len(h.Problems)})
	w.mu.Unlock()
	return w.next.Write(b)
}

// first is the first line said that holds part, and where it is; -1 for none.
func (w *holdsWatch) first(part string) (int, heldAt) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i, s := range w.said {
		if strings.Contains(s.line, part) {
			return i, s
		}
	}
	return -1, heldAt{}
}

// At its start the daemon says, in order: the lease taken, each host's line,
// then, the holds written empty with this process's ID over what a daemon
// before it wrote, the reconcile's work (here a hand run's lock), and then the
// first tick's (here a run started).
func TestTheStartSaysItsStepsInOrder(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c"}, 2)
	d.opts.Hosts = map[string]config.Host{"github.com": {Kind: config.HostGitHub, Identity: config.IdentityToken}}
	before := HoldsWritten{At: d.clock.Now(), PID: 1, Holds: []Hold{{Server: config.ServerAnthropic, Kind: HoldTrouble, Reason: "a daemon before this one's"}}}
	if err := writeHolds(d.p.Holds("p"), before); err != nil {
		t.Fatal(err)
	}
	watch := &holdsWatch{p: d.p, next: d.logged}
	d.opts.Log = slog.New(slog.NewTextHandler(watch, &slog.HandlerOptions{Level: slog.LevelDebug}))
	hand := d.file("c", "run by hand", false, ticket.PriorityNormal)
	d.claimed(hand, leftRun)
	plantRecord(t, d.p, hand, leftRun, d.clock.Now(), func(r *ticket.RunRecord) { r.Unattended = false })
	startLiveRun(t, d.p, "c", leftRun, false)
	tb := d.file("b", "the first tick's", false, ticket.PriorityNormal)
	d.mode(tb.ID, "claim")
	d.start()

	taken, _ := watch.first(`msg="lease taken"`)
	host, atHost := watch.first(`msg="host github.com: github, token"`)
	reconciled, atReconcile := watch.first(`msg="a run started by hand holds its run lock`)
	ticked, _ := watch.first(`msg="run started" ticket=` + tb.ID)
	if taken < 0 || host <= taken || reconciled <= host || ticked <= reconciled {
		t.Errorf("the start's lines are at %d (lease), %d (host), %d (reconcile), %d (first tick):\n%s", taken, host, reconciled, ticked, d.logged.String())
	}
	if said(d.logged.String(), "msg=serving", "max_builder_lanes_per_machine=2") != 1 {
		t.Errorf("the first line does not say how many machine Builder lanes there are:\n%s", d.logged.String())
	}
	if atHost.pid != 1 || atReconcile.pid != os.Getpid() || atReconcile.holds != 0 {
		t.Errorf("the holds file held process %d's as the host's line was said, and %d's with %d holds as the reconcile's was; want 1's, then this process's (%d) with none", atHost.pid, atReconcile.pid, atReconcile.holds, os.Getpid())
	}
	d.finish(tb.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A key GitHub refuses stops the daemon at start before the serve lock and
// the lease are touched; GitHub not reached does not, and the host's line
// says so.
func TestTheDaemonStopsAtStartOnARefusedKeyOnly(t *testing.T) {
	remote := recordsRemote(t)
	p := machineRoot(t, remote)
	proj := config.Project{RecordsRemote: remote}
	reader := machineClone(t, remote, "host-b")
	hosts := map[string]config.Host{"github.com": {Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: "Iv23liTestClient"}}
	logged := &syncBuffer{}
	opts := Options{
		Paths: p, Project: "p", Proj: proj, Version: "t", Machine: "host-a",
		VerifyPin: func() error { return nil }, Hosts: hosts, Log: slog.New(slog.NewTextHandler(logged, nil)),
		AskApp: func(context.Context, string, config.Host) (string, error) {
			return "", fmt.Errorf("a github host in app mode in the hosts table, and %w", &codehost.KeyRefusedError{Reason: "GitHub did not take the JSON Web Token signed with the private key of the GitHub App with client ID Iv23liTestClient (401: A JSON web token could not be decoded)"})
		},
	}
	err := Serve(t.Context(), opts)
	if err == nil || !strings.Contains(err.Error(), "host github.com, a github host in app mode with the App Iv23liTestClient, so the daemon does not start") {
		t.Errorf("a refused key: %v", err)
	}
	if st, _ := ReadLeaseStatus(t.Context(), reader, newClock().Now()); st.Held {
		t.Error("the lease was taken with the App's key refused")
	}
	if _, err := os.Lstat(p.ServeLock("p")); err == nil {
		t.Error("the serve lock was made with the App's key refused")
	}

	const failure = `asking GitHub about the GitHub App with client ID Iv23liTestClient: Get "https://api.github.com/app": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`
	opts.AskApp = func(context.Context, string, config.Host) (string, error) { return "", errors.New(failure) }
	c := newClock()
	tk := newTicker()
	ready := make(chan struct{})
	opts.Now, opts.Ticks = c.Now, tk.ticks
	opts.Ready, opts.afterTick = func() { close(ready) }, func() { tk.done <- struct{}{} }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, opts) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("GitHub not reached stopped the daemon: %v", err)
	case <-time.After(time.Minute):
		t.Fatal("the daemon did not start")
	}
	<-tk.done
	if st, err := ReadLeaseStatus(t.Context(), reader, c.Now()); err != nil || !st.Held || st.Holder.Machine != "host-a" {
		t.Errorf("the lease with GitHub not reached: %+v, %v", st, err)
	}
	if want := "level=WARN msg=\"host github.com: github, app Iv23liTestClient, its key read; GitHub not reached at start: "; !strings.Contains(logged.String(), want) {
		t.Errorf("the daemon did not warn in the host's line (%s):\n%s", want, logged.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// The daemon's records repository bounds each fetch and each push at 90
// seconds.
func TestTheDaemonsRecordsRepositoryIsBoundAt90Seconds(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 1)
	d.start()
	if got := d.server.svc.Repo.Timeout; got != 90*time.Second {
		t.Errorf("the daemon's records repository is bound at %s", got)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}
