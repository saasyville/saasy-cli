package daemon

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// backstopRun is the run the stand-in child says it is.
const backstopRun = "22222222-3333-4444-8555-666666666666"

// lockedLog is a log sink the test reads while the children's goroutines
// write it.
type lockedLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// sessionPerl is the perl a stand-in's session runs, for five minutes: it
// takes a process group of its own, then the stop signal's default action,
// which a shell that ignores the signal would otherwise hand it, and only
// then writes its number to each file its arguments name, up to a "--" among
// them, each to a part file moved into place. A test that reads the number
// and then stops the child thus never stops the session with it: only a kill
// of the session's own group ends it, which is what such a test checks.
const sessionPerl = `setpgrp(0, 0); $SIG{TERM} = "DEFAULT"; for my $f (@ARGV) { last if $f eq "--"; open(my $h, ">", "$f.part") or die; print $h $$; close $h; rename("$f.part", $f) or die } sleep 300`

// lingering is a stand-in for a run that will not end: it says its run ID,
// starts a session in a process group of its own (sessionPerl), which writes
// the group where the launcher writes it and its number to record/session,
// notes each stop signal in record/term and goes on. It sets its trap before
// it says its run ID or its session writes anything, since a test sends the
// stop signal once it has the run ID and the session's number, and one sent
// before the trap ends the stand-in.
func lingering(t *testing.T, runDir, record string) string {
	t.Helper()
	script := `#!/bin/sh
trap 'echo term >> "` + filepath.Join(record, "term") + `"' TERM
echo "run ` + backstopRun + `"
perl -e '` + sessionPerl + `' -- '` + filepath.Join(runDir, runner.GroupFile) + `' '` + filepath.Join(record, "session") + `' &
while true; do sleep 0.1; done
`
	program := filepath.Join(t.TempDir(), "saasy")
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return program
}

// recordsWithoutGit is a project's records under a fresh config root, with
// no git: a records service as ticket's own tests make one.
func recordsWithoutGit(t *testing.T) (config.Paths, *ticket.Service) {
	t.Helper()
	p := config.Paths{Root: t.TempDir()}
	ix, err := ticket.OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	svc := &ticket.Service{Project: "p", Prefix: "sv", Store: ticket.Store{Dir: p.Records("p")}, Index: ix, Actor: "mayor", Machine: "host-a", Builders: []string{"b"}}
	if err := svc.Store.Ensure(); err != nil {
		t.Fatal(err)
	}
	return p, svc
}

// hungRun files a ticket in svc and writes what a run of it left before it
// hung: its claim and its move to in_progress, and its own copy of its
// record in its run directory under p. Its bound is ten minutes.
func hungRun(t *testing.T, p config.Paths, svc *ticket.Service) (*ticket.Ticket, *ticket.RunRecord) {
	t.Helper()
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "past its bound"})
	if err != nil {
		t.Fatal(err)
	}
	limits := config.Limits{Timeout: config.Duration(time.Minute), CheckTimeout: config.Duration(time.Minute), RunTimeout: config.Duration(10 * time.Minute)}.WithDefaults()
	rec := &ticket.RunRecord{
		RunID: backstopRun, Ticket: tk.ID, RunEntry: ticket.BuilderEntry("", config.VendorClaudeCode, "claude-fable-5-1", "high"), Attempt: ticket.AttemptFirst,
		BuilderPart: ticket.BuilderPart{Builder: "b", Branch: "agent/b/" + tk.ID + "-past-its-bound", Gate: []ticket.GateResult{}}, StartedAt: time.Date(2026, 10, 9, 9, 0, 0, 0, time.UTC), Limits: &limits,
	}
	own := svc.As(config.ActorSaasy, backstopRun)
	for _, step := range [][2]string{{ticket.StatusReady, ticket.StatusClaimed}, {ticket.StatusClaimed, ticket.StatusInProgress}} {
		if _, err := own.Transition(t.Context(), tk.ID, []string{step[0]}, step[1], "", rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(p.Run(backstopRun), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := ticket.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Run(backstopRun), "record.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return tk, rec
}

// daemonOver is a daemon's server over svc, with a clock of its own, a log
// the test reads, and a program file that stays as it was read; no lease,
// no ticks.
func daemonOver(t *testing.T, p config.Paths, svc *ticket.Service) (*server, *clock, *lockedLog) {
	t.Helper()
	program := filepath.Join(t.TempDir(), "saasy")
	if err := os.WriteFile(program, []byte("saasy"), 0o755); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(program)
	if err != nil {
		t.Fatal(err)
	}
	prog, err := rememberProgram(real)
	if err != nil {
		t.Fatal(err)
	}
	clk, logged := newClock(), &lockedLog{}
	s := &server{o: Options{Paths: p, Project: "p", Now: clk.Now}, log: slog.New(slog.NewTextHandler(logged, nil)), program: prog, svc: svc, children: NewChildren(), cap: config.DefaultMaxBuilderLanesPerMachine, held: map[string]int{}}
	s.children.runDir = p.Run
	return s, clk, logged
}

// await waits until cond holds, or fails with the log.
func await(t *testing.T, logged *lockedLog, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited in vain for %s\n%s", what, logged.String())
		}
	}
}

// launchHung starts the lingering stand-in as the run of tk, held to bound,
// and waits until it has said its run ID and started its session. record
// is where it notes each stop signal (lingering); session its session's
// process.
func launchHung(t *testing.T, s *server, logged *lockedLog, tk *ticket.Ticket, bound time.Duration) (c *child, record string, session int) {
	t.Helper()
	c = &child{Ticket: tk.ID, Builder: tk.To, Version: tk.Version, Started: s.now(), Bound: bound}
	record, session = launchLingering(t, s, logged, c)
	return c, record, session
}

// launchLingering starts the lingering stand-in as c and waits until it has
// said its run ID and started its session, whose process it returns with the
// folder where it notes each stop signal. The run folder the stand-in writes
// its session's group to is made first, so that the daemon's kill finds the
// group. At the test's end, on a failing path too, the child's group and the
// session's are killed, the session's number read from record/session then,
// and the child's end awaited, so that neither the session, which holds the
// child's output, nor the daemon's readers and its handling of the end
// outlive the test's folders. Neither group is signalled once the child's
// end is seen: the daemon sees it only after the session has let go of the
// child's output and the child is reaped, so both numbers may by then be
// other processes'.
func launchLingering(t *testing.T, s *server, logged *lockedLog, c *child) (record string, session int) {
	t.Helper()
	if err := os.MkdirAll(s.o.Paths.Run(backstopRun), 0o700); err != nil {
		t.Fatal(err)
	}
	record = t.TempDir()
	if err := s.children.launch(lingering(t, s.o.Paths.Run(backstopRun), record), c, nil, nil, nil, t.TempDir(), s.log, s.ended); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-c.ended:
		case <-time.After(20 * time.Second):
			t.Errorf("the child did not end once its session and group were killed\n%s", logged.String())
		}
	})
	t.Cleanup(func() {
		select {
		case <-c.ended:
			return
		default:
		}
		_ = syscall.Kill(-c.PID, syscall.SIGKILL)
		raw, _ := os.ReadFile(filepath.Join(record, "session"))
		if n, _ := strconv.Atoi(strings.TrimSpace(string(raw))); n > 1 {
			_ = syscall.Kill(-n, syscall.SIGKILL)
		}
	})
	await(t, logged, "the child's run ID and session", func() bool {
		raw, err := os.ReadFile(filepath.Join(record, "session"))
		session, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		return err == nil && session > 1 && c.RunID() == backstopRun
	})
	return record, session
}

// The daemon's backstop: a child still going five minutes past its bound gets
// the stop signal to its group, and logged; one still going the stop bound
// after that is killed with its session's group; its end then records the
// failure it could not, from this machine's copy of its record, as saasy, at
// stage run. The integration test over a bare remote is
// TestTheBackstopKillsARunPastItsBoundAndRecordsItsFailure.
func TestTheBackstopHoldsAChildToItsBound(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	tk, rec := hungRun(t, p, svc)
	limits := *rec.Limits
	s, clk, logged := daemonOver(t, p, svc)
	c, record, session := launchHung(t, s, logged, tk, limits.RunTimeout.Std())
	termed := func() int {
		raw, _ := os.ReadFile(filepath.Join(record, "term"))
		return strings.Count(string(raw), "term")
	}

	// Within its bound and the grace: left alone.
	clk.Advance(limits.RunTimeout.Std() + backstopGrace - time.Second)
	s.backstop()
	time.Sleep(300 * time.Millisecond)
	if termed() != 0 || strings.Contains(logged.String(), "past its bound") {
		t.Fatalf("a child within its bound and the grace was stopped:\n%s", logged.String())
	}
	// Past them: the stop signal to its group, once, which it lets pass.
	clk.Advance(time.Second)
	s.backstop()
	await(t, logged, "the stop signal", func() bool { return termed() > 0 })
	s.backstop()
	if n := strings.Count(logged.String(), "run still going past its bound"); n != 1 || !strings.Contains(logged.String(), "bound=10m0s") {
		t.Errorf("the stop signal was logged %d times:\n%s", n, logged.String())
	}
	// Until the stop bound has run: still going.
	clk.Advance(childStopBound - time.Second)
	s.backstop()
	time.Sleep(300 * time.Millisecond)
	if !s.children.Running(tk.ID) || strings.Contains(logged.String(), "is killed") {
		t.Fatalf("a child was killed before the stop bound:\n%s", logged.String())
	}
	// The stop bound: killed with its session, and its failure recorded.
	clk.Advance(time.Second)
	s.backstop()
	select {
	case <-c.ended:
	case <-time.After(20 * time.Second):
		t.Fatalf("the child did not end once killed\n%s", logged.String())
	}
	await(t, logged, "the session to be gone", func() bool { return errors.Is(syscall.Kill(session, 0), syscall.ESRCH) })
	if !strings.Contains(c.exitCode(), "killed") {
		t.Errorf("the child ended with %s", c.exitCode())
	}
	// Failed, then judged: killed before a commit was verified, the
	// run is tried again, and the ticket goes back to ready, retry 1.
	got, err := svc.Store.ReadTicket(tk.ID)
	if err != nil || got.Status != ticket.StatusReady || got.Retries != 1 || len(got.Comments) != 2 {
		t.Fatalf("the ticket: %+v, %v\n%s", got, err, logged.String())
	}
	if cm := got.Comments[0]; cm.Author != config.ActorSaasy || cm.Run != backstopRun || !strings.HasPrefix(cm.Text, "Run "+backstopRun+" failed at run on host-a: ") {
		t.Errorf("the comment: %+v", cm)
	}
	if cm := got.Comments[1]; cm.Author != config.ActorSaasy || cm.Run != backstopRun || !strings.HasPrefix(cm.Text, "retry 1 of 2 after run "+backstopRun+" failed at run: ") {
		t.Errorf("the retry's comment: %+v", cm)
	}
	ran, err := svc.Store.ReadRun(backstopRun)
	if err != nil || ran.Status != ticket.StatusFailed || ran.Failure == nil || ran.Failure.Stage != run.StageRun || ran.EndedAt == nil || !ran.EndedAt.Equal(clk.Now()) {
		t.Fatalf("the run's record: %+v, %v", ran, err)
	}
	for _, want := range []string{"time limit of 10m0s", "killed"} {
		if !strings.Contains(ran.Failure.Reason, want) {
			t.Errorf("the reason %q lacks %q", ran.Failure.Reason, want)
		}
	}
	if ran.Branch != rec.Branch || ran.Model != rec.Model || !ran.StartedAt.Equal(rec.StartedAt) || ran.Limits == nil || *ran.Limits != limits || ran.Machine != "host-a" {
		t.Errorf("the record is not whole: %+v", ran)
	}
	if !strings.Contains(logged.String(), "run killed past its bound; its ticket is failed") {
		t.Errorf("the record's write was not logged:\n%s", logged.String())
	}
}

// The backstop's stop signal comes five minutes past a child's start and its
// bound, by the daemon's clock: not at five minutes less a second, and at five
// minutes.
func TestTheBackstopsStopSignalComesFiveMinutesPastTheBound(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	tk, _ := hungRun(t, p, svc)
	s, clk, logged := daemonOver(t, p, svc)
	c, record, _ := launchHung(t, s, logged, tk, 10*time.Minute)
	termed := func() bool {
		raw, _ := os.ReadFile(filepath.Join(record, "term"))
		return len(raw) > 0
	}
	clk.Advance(10*time.Minute + 5*time.Minute - time.Second)
	s.backstop()
	time.Sleep(300 * time.Millisecond)
	if termed() || strings.Contains(logged.String(), "past its bound") {
		t.Fatalf("a child was sent the stop signal five minutes less a second past its bound:\n%s", logged.String())
	}
	clk.Advance(time.Second)
	s.backstop()
	await(t, logged, "the stop signal five minutes past the bound", termed)
	// Its end handled before the test's folders go.
	s.children.KillAll()
	select {
	case <-c.ended:
	case <-time.After(20 * time.Second):
		t.Fatalf("the child did not end once killed\n%s", logged.String())
	}
}
