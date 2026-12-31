//go:build integration

package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/servelock"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// fakeRunID is what the fake program says once "claimed"; failRunID what it
// says in mode "fail".
const (
	fakeRunID = "11111111-2222-4333-8444-555555555555"
	failRunID = "11111111-2222-4333-8444-666666666666"
)

// fakeProgram is a shell script standing in for saasy, started by the
// daemon as `saasy run <ticket> --unattended ...`. It records its arguments
// under record (record/args-<ticket>, moved there whole, since a test takes
// the file as the sign the child started and reads it then), a shadow's
// (--shadow anywhere among them, a shadow's gate-again's after --gate-again)
// under <ticket>-shadow for <ticket> throughout, what came on its secrets'
// pipe, and which of the secrets' variables and the session's its
// environment holds (record/env-<ticket>,
// there once the rest is), and does what record/mode-<ticket> says: "refuse" ends with
// an error before any run ID, and "says" with record/stderr-<ticket> as its
// error; "claim" says its run ID, waits for record/end-<ticket>, prints a
// result, and ends; a stop signal makes a claiming run write
// record/term-<ticket> and end; "hang" says its run ID, starts a session that
// writes its process to record/session-<ticket> (sessionPerl), and ignores
// the stop signal. The mode is read first, and
// "claim" and "hang" set their trap, or their trap to ignore, before the
// arguments, the first file a test waits on, since a test may signal them
// once it has those, and a signal before the trap would end them as no run
// ends; "fail" says its run ID, waits for
// record/end-<ticket>, takes it away, and ends failed; "script" says the run
// ID in record/run-<ticket>, waits for record/end-<ticket>, takes it away,
// prints record/result-<ticket>, and ends, failed when the result says so;
// "outlive" becomes the Go program named in record/standin, with the same
// process, arguments, and pipes (outlive_integration_test.go).
func fakeProgram(t *testing.T) (program, record string) {
	t.Helper()
	record = t.TempDir()
	script := `#!/bin/sh
rec='` + record + `'
ticket="$2"
case " $* " in *" --shadow "*) ticket="$2-shadow" ;; esac
mode=refuse
[ -f "$rec/mode-$ticket" ] && mode=$(cat "$rec/mode-$ticket")
case "$mode" in
claim) trap 'echo terminated > "$rec/term-$ticket"; echo "error: run failed at session: the run was interrupted" >&2; exit 1' TERM ;;
hang) trap '' TERM ;;
esac
printf '%s\n' "$@" > "$rec/args-$ticket.part"
mv "$rec/args-$ticket.part" "$rec/args-$ticket"
cat 2>/dev/null <&3 > "$rec/pipe-$ticket"
env | grep -E '^(CLAUDE_CODE_OAUTH_TOKEN|ANTHROPIC_API_KEY|GH_TOKEN|SAASY_GITHUB_APP_KEY|SAASY_GITHUB_APP_KEY_FILE|GITLAB_TOKEN|SAASY_SESSION)=' | sed 's/=.*/=set/' | sort > "$rec/env-$ticket.part"
mv "$rec/env-$ticket.part" "$rec/env-$ticket"
case "$mode" in
refuse)
  echo "run $ticket: fetching main" >&2
  echo "error: ticket $ticket was not claimed: preflight failed" >&2
  exit 1
  ;;
busy)
  echo "error: ticket $ticket was not claimed: no repo Builder lane is free" >&2
  exit 75
  ;;
says)
  cat "$rec/stderr-$ticket" >&2
  exit 1
  ;;
claim)
  echo "run ` + fakeRunID + `"
  echo "run ` + fakeRunID + `: ticket $ticket claimed" >&2
  while [ ! -f "$rec/end-$ticket" ]; do sleep 0.05; done
  printf '{\n  "run_id": "` + fakeRunID + `",\n  "ticket": "%s",\n  "status": "in_review",\n  "pr_url": "https://example.invalid/pr/7"\n}\n' "$ticket"
  exit 0
  ;;
hang)
  echo "run ` + fakeRunID + `"
  # A session in a process group of its own, as the launcher starts one,
  # with its group written where the launcher writes it, and its number in
  # the record folder, by the session itself (sessionPerl), and without the
  # run's place, which a run closes to every program it starts.
  mkdir -p "$7/runs/` + fakeRunID + `"
  perl -e '` + sessionPerl + `' -- "$7/runs/` + fakeRunID + `/` + runner.GroupFile + `" "$rec/session-$ticket" 4>&- &
  while true; do sleep 0.2; done
  ;;
fail)
  echo "run ` + failRunID + `"
  while [ ! -f "$rec/end-$ticket" ]; do sleep 0.05; done
  rm -f "$rec/end-$ticket"
  printf '{\n  "run_id": "` + failRunID + `",\n  "ticket": "%s",\n  "status": "failed"\n}\n' "$ticket"
  echo "error: run ` + failRunID + ` failed at pull-request" >&2
  exit 1
  ;;
script)
  echo "run $(cat "$rec/run-$ticket")"
  while [ ! -f "$rec/end-$ticket" ]; do sleep 0.05; done
  rm -f "$rec/end-$ticket"
  cat "$rec/result-$ticket"
  grep -q '"status": "failed"' "$rec/result-$ticket" && exit 1
  exit 0
  ;;
outlive)
  SAASY_TEST_ROLE=standin SAASY_TEST_RECORD="$rec" exec "$(cat "$rec/standin")" "$@"
  ;;
esac
`
	// At its real place: the program is remembered with every link
	// resolved, and the temp folder is reached through one on macOS.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program = filepath.Join(dir, "saasy")
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return program, record
}

// killSessionAtEnd kills, at the test's end, the group of the session whose
// number a stand-in writes to file, read when the test ends, so that a test
// that fails at any step after the session's start leaves it to no one; a
// file with no number above 1 has nothing signalled. The func it returns is
// called once the test has seen the session gone, after which nothing is
// signalled, since the number may by then be another process's.
func killSessionAtEnd(t *testing.T, file string) (seenGone func()) {
	t.Helper()
	gone := false
	t.Cleanup(func() {
		if gone {
			return
		}
		raw, _ := os.ReadFile(file)
		if n, _ := strconv.Atoi(strings.TrimSpace(string(raw))); n > 1 {
			_ = syscall.Kill(-n, syscall.SIGKILL)
		}
	})
	return func() { gone = true }
}

// childSecrets is what the fake program of the ticket id recorded of its
// secrets once it has: which of their variables its environment held, and
// what came on its pipe.
func (d *dispatcher) childSecrets(id string) (env, pipe string) {
	d.t.Helper()
	var raw []byte
	d.await("the child's environment to be recorded", func() bool {
		var err error
		raw, err = os.ReadFile(filepath.Join(d.record, "env-"+id))
		return err == nil
	})
	piped, _ := os.ReadFile(filepath.Join(d.record, "pipe-"+id))
	return string(raw), string(piped)
}

// dispatcher is a daemon under test: this machine's config root with the
// records and a charter, a fake program, and the Chief's own records clone
// on another machine to file tickets from.
type dispatcher struct {
	t       *testing.T
	p       config.Paths
	remote  string
	program string
	record  string
	mayor   *ticket.Service
	logged  *syncBuffer
	clock   *clock
	ticker  *ticker
	wake    chan struct{}
	server  *server
	cancel  context.CancelCauseFunc
	done    chan error
	opts    Options
	builder []string
}

func newDispatcher(t *testing.T, builders []string, cap int) *dispatcher {
	t.Helper()
	remotes := map[string]string{}
	for _, b := range builders {
		remotes[b] = "git@example.invalid:o/" + b + ".git"
	}
	return newDispatcherOn(t, builders, remotes, cap)
}

// newDispatcherOn is newDispatcher with each Builder's remote, each Builder
// with a batch of shadows (testutil.ShadowBatch), so that a ticket marked for
// any is owed its shadow.
func newDispatcherOn(t *testing.T, builders []string, remotes map[string]string, cap int) *dispatcher {
	t.Helper()
	remote := recordsRemote(t)
	p := machineRoot(t, remote)
	toml := testutil.CharterHead("sv")
	for _, b := range builders {
		toml += testutil.CharterBuilder(b, remotes[b], "go")
	}
	for _, b := range builders {
		toml += testutil.ShadowBatch(b)
	}
	testutil.Charter(t, p.Charter("p"), toml)
	setCap(t, p, cap)
	program, record := fakeProgram(t)
	prog, err := rememberProgram(program)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := ticket.OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	mayor := &ticket.Service{
		Project: "p", Prefix: "sv", Store: ticket.Store{Dir: machineClone(t, remote, "host-b").Dir}, Index: ix,
		Actor: "mayor", Machine: "host-b", Builders: builders,
		Warn: func(msg string) { t.Log("mayor:", msg) },
	}
	mayor.Repo = &vcs.Repo{Dir: mayor.Store.Dir, Name: "mayor", Email: "mayor@host-b", Timeout: 30 * time.Second, Held: true, Origin: remote}
	d := &dispatcher{t: t, p: p, remote: remote, program: program, record: record, mayor: mayor, logged: &syncBuffer{}, clock: newClock(), ticker: newTicker(), wake: make(chan struct{}, 1), builder: builders}
	d.opts = Options{
		Paths: p, Project: "p", Proj: config.Project{RecordsRemote: remote}, Version: "t", Machine: "host-a",
		VerifyPin: func() error { return nil }, Program: prog,
		Secrets: run.Secrets{Accounts: map[string]runner.Secret{testutil.ClaudeSecret: claudeLogin}, GitHub: "github-token-of-twenty-chars"},
		Cap:     cap, Wake: d.wake,
		Log: slog.New(slog.NewTextHandler(d.logged, &slog.HandlerOptions{Level: slog.LevelDebug})), Now: d.clock.Now, Ticks: d.ticker.ticks,
		afterTick: func() { d.ticker.done <- struct{}{} },
		serverSet: func(s *server) { d.server = s },
	}
	return d
}

// start runs the daemon and waits for its first tick.
func (d *dispatcher) start() {
	d.t.Helper()
	ready := make(chan struct{})
	d.opts.Ready = func() { close(ready) }
	ctx, cancel := context.WithCancelCause(context.Background())
	d.cancel = cancel
	d.done = make(chan error, 1)
	go func() { d.done <- Serve(ctx, d.opts) }()
	select {
	case <-ready:
	case err := <-d.done:
		d.t.Fatalf("serve ended before it was ready: %v\n%s", err, d.logged.String())
	case <-time.After(time.Minute):
		d.t.Fatal("serve did not become ready")
	}
	<-d.ticker.done
}

// stop stops the daemon and returns how Serve ended.
func (d *dispatcher) stop() error {
	d.t.Helper()
	d.cancel(errors.New("the test stops it"))
	select {
	case err := <-d.done:
		return err
	case <-time.After(time.Minute):
		d.t.Fatalf("serve did not stop\n%s", d.logged.String())
		return nil
	}
}

func (d *dispatcher) tick() { d.ticker.tick(d.t, d.clock.Now()) }

// file files a ready task from the Chief's machine and pushes it.
func (d *dispatcher) file(builder, title string, urgent bool, priority int) *ticket.Ticket {
	d.t.Helper()
	if err := d.mayor.Refresh(context.Background()); err != nil {
		d.t.Fatal(err)
	}
	tk, err := d.mayor.Create(context.Background(), ticket.Ticket{To: builder, Title: title, Urgent: urgent, Priority: priority})
	if err != nil {
		d.t.Fatal(err)
	}
	return tk
}

func (d *dispatcher) mode(id, mode string) {
	d.t.Helper()
	d.writeWhole("mode-"+id, mode)
}

// writeWhole writes a file of the record folder that the fake reads at a
// start, which may be going as the test writes it: written beside its place
// and moved there, so that the fake reads the old file or the new one, never
// one that is empty or half written.
func (d *dispatcher) writeWhole(name, content string) {
	d.t.Helper()
	part := filepath.Join(d.record, name+".part")
	if err := os.WriteFile(part, []byte(content), 0o644); err != nil {
		d.t.Fatal(err)
	}
	if err := os.Rename(part, filepath.Join(d.record, name)); err != nil {
		d.t.Fatal(err)
	}
}

func (d *dispatcher) end(id string) {
	d.t.Helper()
	if err := os.WriteFile(filepath.Join(d.record, "end-"+id), nil, 0o644); err != nil {
		d.t.Fatal(err)
	}
}

func (d *dispatcher) started(id string) bool {
	_, err := os.Lstat(filepath.Join(d.record, "args-"+id))
	return err == nil
}

// finish ends a claiming run, waits for the daemon to see it end, and does
// what a real run would have done with the ticket: moves it on, here to
// in_review from the Chief's machine, since the fake writes no records. A
// ticket left ready would be picked again.
func (d *dispatcher) finish(id string) {
	d.t.Helper()
	before := d.server.children.Count()
	d.end(id)
	d.await("the run of "+id+" to end", func() bool { return d.server.children.Count() < before })
	if err := d.mayor.Refresh(context.Background()); err != nil {
		d.t.Fatal(err)
	}
	if _, err := d.mayor.SetStatus(context.Background(), id, ticket.StatusInReview); err != nil {
		d.t.Fatal(err)
	}
}

// await waits until cond holds, or fails.
func (d *dispatcher) await(what string, cond func() bool) {
	d.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			d.t.Fatalf("waited in vain for %s\n%s", what, d.logged.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The pick, urgent first, then priority, then the oldest, under the cap, with a
// paused Builder skipped and a repository whose lane the records say is held
// skipped; the launch from the remembered program with the daemon's
// root and the secrets; a refused run's ticket waits, and is tried at once when it
// changes, its wait beginning anew; a wake ticks at once; a stop signals each child's group.
func TestTheDispatcherPicksLaunchesHoldsAndStops(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c", "e", "f"}, 2)
	ctx := context.Background()
	// b's ticket is urgent and refused by the fake; c's and e's run; f has
	// two, the older first.
	tb := d.file("b", "urgent b", true, ticket.PriorityLow)
	tc := d.file("c", "c", false, ticket.PriorityNormal)
	te := d.file("e", "e", false, ticket.PriorityHigh)
	tf1 := d.file("f", "f older", false, ticket.PriorityNormal)
	tf2 := d.file("f", "f newer", false, ticket.PriorityNormal)
	d.mode(tc.ID, "claim")
	d.mode(te.ID, "claim")
	d.mode(tf1.ID, "claim")
	d.mode(tf2.ID, "claim")
	d.start()

	// The first tick: b first (urgent), then e (priority high); the cap is
	// two, so c and f wait. b refuses at once, and its next start waits.
	d.await("b's refusal", func() bool { return d.server.backedOff(tb.ID) })
	d.await("e's start", func() bool { return d.started(te.ID) })
	if d.started(tc.ID) || d.started(tf1.ID) {
		t.Fatalf("the first pick: b %v, e %v, c %v, f %v", d.started(tb.ID), d.started(te.ID), d.started(tc.ID), d.started(tf1.ID))
	}
	args, _ := os.ReadFile(filepath.Join(d.record, "args-"+te.ID))
	want := "run\n" + te.ID + "\n--unattended\n--project\np\n--root\n" + d.p.Root + "\n--picked-for\n" + te.To + "\n--place-fd\n4\n--json\n--secrets-fd\n3\n"
	if string(args) != want {
		t.Errorf("the child's arguments:\n%s\nwant:\n%s", args, want)
	}
	// The secrets are on the child's pipe, and none is in its environment.
	if env, pipe := d.childSecrets(te.ID); env != "" || !strings.Contains(pipe, `"ANTHROPIC_API_KEY":"login-token-of-twenty-chars","GH_TOKEN":"github-token-of-twenty-chars"`) {
		t.Errorf("the child's secrets: its environment %q", env)
	}
	// The child's run ID line is read on the daemon's goroutine, after the
	// child wrote its environment: waited for, not looked for.
	d.await("the run ID line to be read", func() bool {
		return strings.Contains(d.logged.String(), "ticket claimed") && strings.Contains(d.logged.String(), "run="+fakeRunID)
	})
	if !strings.Contains(d.logged.String(), "run refused before it claimed") || !strings.Contains(d.logged.String(), "preflight failed") {
		t.Errorf("the refusal and its reason were not logged:\n%s", d.logged.String())
	}

	// The next tick: b waits, e is going, so c is started (the cap); f
	// still waits. Nothing is started twice.
	d.tick()
	d.await("c's start", func() bool { return d.started(tc.ID) })
	if d.started(tf1.ID) || d.server.children.Count() != 2 {
		t.Fatalf("the second pick: f %v, %d children", d.started(tf1.ID), d.server.children.Count())
	}
	// e ends with its result: logged with the pull request; the room goes
	// to f's older ticket at the next tick, and f's newer waits for f.
	d.finish(te.ID)
	if !strings.Contains(d.logged.String(), "run ended") || !strings.Contains(d.logged.String(), "pr=https://example.invalid/pr/7") || !strings.Contains(d.logged.String(), "status=in_review") {
		t.Errorf("e's end:\n%s", d.logged.String())
	}
	d.tick()
	d.await("f's older ticket to start", func() bool { return d.started(tf1.ID) })
	if d.started(tf2.ID) {
		t.Fatal("f's newer ticket was started beside its older one")
	}
	d.finish(tf1.ID)
	d.tick()
	d.await("f's newer ticket to start once the older ended", func() bool { return d.started(tf2.ID) })
	d.finish(tf2.ID)
	d.finish(tc.ID)

	// The wait: b's ticket is not tried again within its minute, however many
	// ticks, though it was told why; a change of it is tried at the next, and,
	// refused again, waits one minute and no more.
	if err := os.Remove(filepath.Join(d.record, "args-"+tb.ID)); err != nil {
		t.Fatal(err)
	}
	d.tick()
	d.tick()
	if d.started(tb.ID) {
		t.Fatal("a refused ticket was started again before its wait was over")
	}
	if told := d.saidAtOrigin(tb.ID); len(told) != 1 || !strings.Contains(told[0].Text, "its run was refused before its claim: ") || !strings.Contains(told[0].Text, "preflight failed") {
		t.Errorf("the refused ticket was told %+v", told)
	}
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.Comment(ctx, tb.ID, "mended"); err != nil {
		t.Fatal(err)
	}
	d.tick()
	d.await("the changed ticket to be tried", func() bool { return d.started(tb.ID) })
	d.await("b's second refusal", func() bool { return d.server.backedOff(tb.ID) })
	d.await("both waits in the log", func() bool { return said(d.logged.String(), "its next start waits", tb.ID, "waits=1m0s") == 2 })

	// A paused Builder is skipped, and unpausing lets it run; the pause
	// and unpause commands wake the daemon (servelock), which a test
	// sends as the wake itself.
	tb2 := d.file("b", "b again", false, ticket.PriorityNormal)
	d.mode(tb2.ID, "claim")
	if err := run.SetPause(d.p, "p", run.Pause{Builder: "b", By: "mayor", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	d.tick()
	if d.started(tb2.ID) {
		t.Fatal("a paused Builder's ticket was started")
	}
	if _, err := run.ClearPause(d.p, "p", "b"); err != nil {
		t.Fatal(err)
	}
	d.wake <- struct{}{}
	select {
	case <-d.ticker.done:
	case <-time.After(time.Minute):
		t.Fatal("the wake did not tick")
	}
	d.await("the wake's tick to start the unpaused Builder's ticket", func() bool { return d.started(tb2.ID) })

	// One lane a repository by the records: a ticket of e claimed on the other
	// machine keeps e's next ticket from being picked here, until it is closed.
	te2 := d.file("e", "e while busy", false, ticket.PriorityNormal)
	te3 := d.file("e", "e next", false, ticket.PriorityNormal)
	d.mode(te3.ID, "claim")
	otherOwn := d.mayor.As(config.ActorSaasy, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12")
	if _, err := otherOwn.Transition(ctx, te2.ID, []string{ticket.StatusReady}, ticket.StatusClaimed, "", &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12", Ticket: te2.ID, BuilderPart: ticket.BuilderPart{Builder: "e"}, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	d.tick()
	if d.started(te3.ID) {
		t.Fatal("a ticket was started on a repository whose lane a ticket claimed on another machine holds")
	}
	if _, err := otherOwn.Transition(ctx, te2.ID, []string{ticket.StatusClaimed}, ticket.StatusFailed, "x", &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12", Ticket: te2.ID, BuilderPart: ticket.BuilderPart{Builder: "e"}, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: time.Now(), Status: ticket.StatusClaimed, Failure: &ticket.RunFailure{Stage: "gate", Reason: "x"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.SetStatus(ctx, te2.ID, ticket.StatusDone); err != nil {
		t.Fatal(err)
	}
	d.tick()
	d.await("e's next ticket to start once the lane was free", func() bool { return d.started(te3.ID) })
	d.await("both runs to say their run ID", func() bool {
		for _, c := range d.server.children.all() {
			if c.RunID() == "" {
				return false
			}
		}
		return true
	})

	// The stop: each child's group gets the stop signal; the fake records
	// its failure and ends; the lease is released.
	if n := d.server.children.Count(); n != 2 {
		t.Fatalf("%d children before the stop, want 2 (b again, e next)", n)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
	for _, id := range []string{tb2.ID, te3.ID} {
		if _, err := os.Lstat(filepath.Join(d.record, "term-"+id)); err != nil {
			t.Errorf("the run of %s was not told to stop: %v", id, err)
		}
	}
	if st, err := ReadLeaseStatus(ctx, d.mayor.Repo, d.clock.Now()); err != nil || st.Held {
		t.Errorf("the lease after the stop: %+v, %v", st, err)
	}
	log := d.logged.String()
	for _, want := range []string{"stopping the runs going", "every run has ended", "lease released"} {
		if !strings.Contains(log, want) {
			t.Errorf("want %q in the log:\n%s", want, log)
		}
	}
	if idx := strings.Index(log, "every run has ended"); idx < 0 || !strings.Contains(log[idx:], "lease released") {
		t.Error("the lease was released before the runs had ended")
	}
}

// The log is given the message's lines apart, and a search of either line
// alone finds no secret.
func TestServeTakesASecretOverTwoLinesOutOfAChildsError(t *testing.T) {
	d := newDispatcher(t, []string{"a"}, 1)
	tk := d.file("a", "its run is refused", false, ticket.PriorityNormal)
	d.mode(tk.ID, "says")
	d.writeWhole("stderr-"+tk.ID, `{"error":{"code":"a-cause","message":"it said github-token\n-of-twenty-chars"}}`+"\n")
	d.start()
	d.await("the refusal", func() bool { return said(d.logged.String(), "run refused before it claimed") == 1 })
	if log := d.logged.String(); strings.Contains(log, "it said github-token") || strings.Contains(log, "-of-twenty-chars") || said(log, "run says", "removed", "the GitHub token") != 1 {
		t.Errorf("the child's error in the log:\n%s", log)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Over a bare remote, a task at changes_requested, which holds its lane, is
// picked before an older, urgent ready one of the same repository, launched as
// any run is, as `saasy run <ticket> --unattended`, which continues its branch;
// one whose dependency is not done is not picked; and a ready task of another
// repository is picked in the same tick, not held back by it. The ready task of
// the round's repository is the next once the round's is done.
func TestTheDaemonPicksAChangesRequestedTaskFirst(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c", "e"}, 3)
	ctx := context.Background()
	older := d.file("b", "an older, urgent ready task", true, ticket.PriorityHigh)
	other := d.file("c", "another builder's ready task", false, ticket.PriorityLow)
	asked := func(builder, title string, depends ...string) *ticket.Ticket {
		t.Helper()
		tk, err := d.mayor.Create(ctx, ticket.Ticket{To: builder, Title: title, DependsOn: depends})
		if err == nil {
			tk, err = d.mayor.Update(ctx, tk.ID, "its round", func(x *ticket.Ticket) error {
				x.Status, x.HoldsLane = ticket.StatusChangesRequested, true
				return nil
			})
		}
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	round := asked("b", "a round the reviewer asked for")
	undone, err := d.mayor.Create(ctx, ticket.Ticket{To: "e", Title: "not done", Status: ticket.StatusBacklog})
	if err != nil {
		t.Fatal(err)
	}
	waiting := asked("e", "a round whose dependency is not done", undone.ID)
	for _, tk := range []*ticket.Ticket{older, other, round, waiting} {
		d.mode(tk.ID, "claim")
	}
	d.start()
	d.await("the round's and the other builder's starts", func() bool { return d.started(round.ID) && d.started(other.ID) })
	if d.started(older.ID) || d.started(waiting.ID) {
		t.Fatalf("the first pick: the older ready task %v, the round waiting on its dependency %v", d.started(older.ID), d.started(waiting.ID))
	}
	args, _ := os.ReadFile(filepath.Join(d.record, "args-"+round.ID))
	if want := "run\n" + round.ID + "\n--unattended\n--project\np\n--root\n" + d.p.Root + "\n--picked-for\n" + round.To + "\n--place-fd\n4\n--json\n--secrets-fd\n3\n"; string(args) != want {
		t.Errorf("the round's arguments:\n%s\nwant:\n%s", args, want)
	}
	d.finish(round.ID)
	d.tick()
	if d.started(older.ID) {
		t.Error("the ready task was started while the round's ticket holds the lane, in review")
	}
	if _, err := d.mayor.SetStatus(ctx, round.ID, ticket.StatusDone); err != nil {
		t.Fatal(err)
	}
	d.tick()
	d.await("the ready task once the round's was done", func() bool { return d.started(older.ID) })
	if d.started(waiting.ID) {
		t.Error("a round whose dependency is not done was started")
	}
	d.finish(older.ID)
	d.finish(other.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Two Builders alike but for their kind, a code one and a contracts one, are
// picked alike: each one's ready task starts at the first tick, started with
// the same arguments but its ticket and its own name, the Builder it was picked
// for. What else a kind leaves alone is run's
// TestABuildersKindChangesItsProtocolAndItsEntryAlone.
func TestTwoBuildersAlikeButForTheirKindArePickedAlike(t *testing.T) {
	d := newDispatcher(t, []string{"api", "schemas"}, 2)
	table := func(name, kind string) string {
		return strings.Replace(testutil.CharterBuilder(name, "git@example.invalid:o/"+name+".git", "go"), `kind = "code"`, `kind = "`+kind+`"`, 1)
	}
	testutil.CharterCommit(t, d.p.Charter("p"), map[string]string{"charter.toml": testutil.CharterHead("sv") + table("api", config.KindCode) + table("schemas", config.KindContracts)}, "kinds")
	code, contracts := d.file("api", "a code task", false, ticket.PriorityNormal), d.file("schemas", "a contracts task", false, ticket.PriorityNormal)
	d.mode(code.ID, "claim")
	d.mode(contracts.ID, "claim")
	d.start()
	d.await("both tasks' starts", func() bool { return d.started(code.ID) && d.started(contracts.ID) })
	args := func(tk *ticket.Ticket) string {
		return strings.NewReplacer(tk.ID, "<ticket>", "--picked-for\n"+tk.To+"\n", "--picked-for\n<builder>\n").Replace(argsOf(d.record, tk.ID))
	}
	if a, b := args(code), args(contracts); a != b || !strings.Contains(a, "--picked-for\n<builder>\n") {
		t.Errorf("the code task was started with\n%s\nand the contracts task with\n%s", a, b)
	}
	d.finish(code.ID)
	d.finish(contracts.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A charter with uncommitted changes holds every dispatch, said once; once
// committed, dispatch goes on. A charter at a new commit ends the wait after a
// refusal, and its count. The charter is read only when there is something to
// pick.
func TestAnUncommittedCharterHoldsDispatch(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	d.start()
	charter := d.p.Charter("p")
	note := filepath.Join(charter, "README.md")
	if err := os.WriteFile(note, []byte("not committed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Nothing to pick: the charter is not looked at.
	d.tick()
	if strings.Contains(d.logged.String(), "holds every dispatch") {
		t.Fatal("the charter was read with nothing to pick")
	}
	tb := d.file("b", "b", false, ticket.PriorityNormal)
	d.mode(tb.ID, "claim")
	for i := 0; i < 3; i++ {
		d.tick()
	}
	if d.started(tb.ID) {
		t.Fatal("a ticket was started under an uncommitted charter")
	}
	if n := strings.Count(d.logged.String(), "holds every dispatch"); n != 1 {
		t.Errorf("the hold was said %d times:\n%s", n, d.logged.String())
	}
	if !strings.Contains(d.logged.String(), "uncommitted changes (README.md)") {
		t.Errorf("the reason names the file:\n%s", d.logged.String())
	}
	testutil.CharterCommit(t, charter, map[string]string{"README.md": "committed\n"}, "a note")
	d.tick()
	d.await("the ticket to start after the commit", func() bool { return d.started(tb.ID) })
	if !strings.Contains(d.logged.String(), "the charter reads again") {
		t.Fatalf("after the commit:\n%s", d.logged.String())
	}
	d.finish(tb.ID)

	// A refused ticket waits; a charter that moves has it tried at the next tick,
	// and, refused again, it waits one minute as at first, and is told once more.
	tb2 := d.file("b", "refused", false, ticket.PriorityNormal)
	waited := func(wait string, times int) func() bool {
		return func() bool {
			return said(d.logged.String(), "its next start waits", tb2.ID, "waits="+wait) == times && d.server.backedOff(tb2.ID)
		}
	}
	d.tick()
	d.await("the refusal", waited("1m0s", 1))
	d.clock.Advance(backoffFirst)
	d.tick()
	d.await("the second refusal in a row", waited("2m0s", 1))
	d.tick()
	d.tick()
	if err := os.Remove(filepath.Join(d.record, "args-"+tb2.ID)); err != nil {
		t.Fatal(err)
	}
	if d.tick(); d.started(tb2.ID) || len(d.saidAtOrigin(tb2.ID)) != 1 {
		t.Fatalf("before the charter moved: started %v, told %+v\n%s", d.started(tb2.ID), d.saidAtOrigin(tb2.ID), d.logged.String())
	}
	testutil.CharterCommit(t, charter, map[string]string{"README.md": "moved\n"}, "moved")
	d.tick()
	d.await("the try after the charter moved", func() bool { return d.started(tb2.ID) })
	d.await("its refusal", waited("1m0s", 2))
	d.tick()
	if told := d.saidAtOrigin(tb2.ID); len(told) != 2 || said(d.logged.String(), "the charter moved; every start that waits after a refusal is tried again now", "waited=1") != 1 {
		t.Errorf("after the charter moved: told %+v\n%s", told, d.logged.String())
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// The wait of a ticket whose run was refused before its claim ends, and its count,
// once the commit this machine keeps for the project's rules changes, as a sync of
// the studio changes it, and the ticket is tried at the next pick. While the rules
// cannot be read, no wait ends for them, the reason is said once, and other tickets
// are still started; once they read again the ticket is tried again, though the
// commit is the one it was. A pick with the commit unmoved ends no wait.
func TestASyncOfTheProjectsRulesLetsHeldTicketsGo(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c"}, 2)
	studio := d.p.Studio("p")
	if err := os.MkdirAll(filepath.Join(studio, config.StudioRulesDir), 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, studio, "init", "-q", "-b", "main")
	rules := func(words string) (commit string) {
		for name, text := range map[string]string{
			config.StudioRulesFile:     "- **Words** (`town-words`). " + words + "\n",
			config.StudioRuleRolesFile: "[[rule]]\nid = \"town-words\"\nroles = [\"builder\"]\n",
		} {
			if err := os.WriteFile(filepath.Join(studio, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		testutil.Git(t, studio, "add", "-A")
		testutil.Git(t, studio, "commit", "-q", "-m", "rules")
		return testutil.GitOut(t, studio, "rev-parse", "HEAD")
	}
	// What a sync does last: it keeps the commit it leaves.
	sync := func(commit string) { testutil.Git(t, studio, "update-ref", studioindex.SyncedRef, commit) }
	first := rules("Plain ones.")

	d.start()
	held := d.file("b", "refused", false, ticket.PriorityNormal)
	args := filepath.Join(d.record, "args-"+held.ID)
	refusals := 0
	refusedAgain := func(when string) {
		t.Helper()
		refusals++
		d.await("the ticket to be tried "+when, func() bool { return d.started(held.ID) })
		// Each is the first in a row: the wait's count ended too.
		d.await("the refusal "+when, func() bool {
			return d.server.backedOff(held.ID) && said(d.logged.String(), "its next start waits", held.ID, "waits=1m0s") == refusals
		})
		if err := os.Remove(args); err != nil {
			t.Fatal(err)
		}
	}
	staysHeld := func(when string) {
		t.Helper()
		for range 2 {
			d.tick()
			if !d.server.backedOff(held.ID) || d.started(held.ID) {
				t.Fatalf("the ticket's wait ended %s:\n%s", when, d.logged.String())
			}
		}
	}

	// The studio holds rules this machine never synced, so a run is refused.
	d.tick()
	refusedAgain("with the rules not known")
	staysHeld("with the rules still not known")
	const unknown = "which of the project's rules are in force here cannot be told"
	if n := strings.Count(d.logged.String(), unknown); n != 1 {
		t.Errorf("the rules not known were said %d times, want once:\n%s", n, d.logged.String())
	}
	other := d.file("c", "claims", false, ticket.PriorityNormal)
	d.mode(other.ID, "claim")
	d.tick()
	d.await("another ticket to start with the rules not known", func() bool { return d.started(other.ID) })
	d.finish(other.ID)

	sync(first)
	d.tick()
	refusedAgain("after the sync")
	staysHeld("with the commit unmoved")

	// A commit that is not here, and then the one it was.
	ref := filepath.Join(studio, ".git", filepath.FromSlash(studioindex.SyncedRef))
	if err := os.WriteFile(ref, []byte(strings.Repeat("b", 40)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	staysHeld("by a commit that cannot be read")
	if n := strings.Count(d.logged.String(), unknown); n != 2 {
		t.Errorf("the rules not known were said %d times, want once for each time:\n%s", n, d.logged.String())
	}
	if err := os.WriteFile(ref, []byte(first+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d.tick()
	refusedAgain("once the rules read again")

	sync(rules("Plainer ones."))
	d.tick()
	refusedAgain("after a sync of other rules")
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A stop: a child that ignores the stop signal is killed by its group after
// the bound, and the lease is released after that.
func TestAStopKillsWhatIgnoresTheSignal(t *testing.T) {
	was := childStopBound
	childStopBound = 2 * time.Second
	t.Cleanup(func() { childStopBound = was })
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "hangs", false, ticket.PriorityNormal)
	d.mode(tb.ID, "hang")
	sessionSeenGone := killSessionAtEnd(t, filepath.Join(d.record, "session-"+tb.ID))
	d.start()
	d.await("the hanging run to start", func() bool { return d.server.children.Count() == 1 })
	c := d.server.children.all()[0]
	d.await("its run ID", func() bool { return c.RunID() == fakeRunID })
	d.await("its session", func() bool { _, err := os.Lstat(filepath.Join(d.record, "session-"+tb.ID)); return err == nil })
	raw, err := os.ReadFile(filepath.Join(d.record, "session-"+tb.ID))
	if err != nil {
		t.Fatal(err)
	}
	session, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(session, 0); err != nil {
		t.Fatalf("the session stand-in is not running: %v", err)
	}
	began := time.Now()
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
	// The session, in a group of its own, was killed with the child.
	d.await("the session to be gone", func() bool {
		return errors.Is(syscall.Kill(session, 0), syscall.ESRCH)
	})
	sessionSeenGone()
	if took := time.Since(began); took < childStopBound || took > childStopBound+20*time.Second {
		t.Errorf("the stop took %s; want the bound of %s and a little", took, childStopBound)
	}
	if d.server.children.Count() != 0 {
		t.Error("a child is still in the set after the kill")
	}
	if !strings.Contains(d.logged.String(), "killed") || !strings.Contains(c.exitCode(), "killed") {
		t.Errorf("the kill: exit %q\n%s", c.exitCode(), d.logged.String())
	}
	if st, _ := ReadLeaseStatus(context.Background(), d.mayor.Repo, d.clock.Now()); st.Held {
		t.Error("the lease was not released after the kill")
	}
}

// A lost lease stops the dispatch, and the runs going end on their own;
// the daemon ends when they have.
func TestALostLeaseLetsTheRunsFinish(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "going", false, ticket.PriorityNormal)
	d.mode(tb.ID, "claim")
	d.start()
	d.await("the run to start", func() bool { return d.server.children.Count() == 1 })
	// The other machine takes the lease past expiry; this machine's renewal
	// loses.
	cOther := newClock()
	cOther.Advance(d.clock.Now().Sub(newClock().Now()) + LeaseFor)
	other := &Lease{Store: d.mayor.Repo, Machine: "host-b", PID: 9, Version: "t", Now: cOther.Now}
	if err := other.Take(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	d.clock.Advance(RenewEvery)
	d.ticker.ticks <- d.clock.Now()
	select {
	case err := <-d.done:
		t.Fatalf("serve ended while a run was going: %v", err)
	case <-time.After(2 * time.Second):
	}
	if !strings.Contains(d.logged.String(), "the runs going on here end on their own") {
		t.Errorf("the log:\n%s", d.logged.String())
	}
	d.end(tb.ID)
	select {
	case err := <-d.done:
		if !errors.Is(err, ErrLeaseLost) {
			t.Errorf("serve ended with: %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("serve did not end once the run had")
	}
	if _, err := os.Lstat(filepath.Join(d.record, "term-"+tb.ID)); err == nil {
		t.Error("the run was told to stop, though the lease was only lost")
	}
	if st, _ := ReadLeaseStatus(context.Background(), d.mayor.Repo, cOther.Now()); !st.Held || st.Holder.Machine != "host-b" {
		t.Errorf("the other machine's lease after this machine's daemon ended: %+v", st)
	}
}

// failedRun writes, from the Chief's clone, a run of tk on this machine that
// claimed it and failed at its pull request with its commit verified, saying
// comment as it failed, and that its gate-again is owed.
func (d *dispatcher) failedRun(tk *ticket.Ticket, runID, comment string) {
	d.t.Helper()
	ctx := context.Background()
	if err := d.mayor.Refresh(ctx); err != nil {
		d.t.Fatal(err)
	}
	rec := &ticket.RunRecord{RunID: runID, Ticket: tk.ID, BuilderPart: ticket.BuilderPart{Builder: tk.To, Gate: []ticket.GateResult{}, VerifiedCommit: strings.Repeat("c", 40)},
		RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: d.clock.Now(), Machine: "host-a"}
	own := d.mayor.As(config.ActorSaasy, runID)
	if _, err := own.Transition(ctx, tk.ID, []string{ticket.StatusReady}, ticket.StatusClaimed, "", rec); err != nil {
		d.t.Fatal(err)
	}
	rec.Failure = &ticket.RunFailure{Stage: run.StagePR, Reason: "it did not go through"}
	if _, err := own.Transition(ctx, tk.ID, []string{ticket.StatusClaimed}, ticket.StatusFailed, comment, rec); err != nil {
		d.t.Fatal(err)
	}
	if _, err := own.Update(ctx, tk.ID, "a gate-again owed", func(x *ticket.Ticket) error { x.GateAgainOwed = runID; return nil }); err != nil {
		d.t.Fatal(err)
	}
}

// awayAndBack moves the records' remote away, and returns the func that puts
// it back, which the test's end calls too.
func (d *dispatcher) awayAndBack() (back func()) {
	d.t.Helper()
	away := d.remote + ".away"
	if err := os.Rename(d.remote, away); err != nil {
		d.t.Fatal(err)
	}
	back = func() {
		if _, err := os.Lstat(away); err == nil {
			if err := os.Rename(away, d.remote); err != nil {
				d.t.Error(err)
			}
		}
	}
	d.t.Cleanup(back)
	return back
}

// A ticket waits while the lease is past its end and the remote is away: no
// child starts, past the end with no renewal tried since, nor at the ticks
// whose renewals get no answer; the tick whose renewal lands starts it, in
// that same tick. The ticket reaches this machine's copy while its Builder is
// paused here.
func TestATicketWaitsWhileTheLeaseIsPastItsEnd(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	if err := run.SetPause(d.p, "p", run.Pause{Builder: "b", By: "mayor", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	tb := d.file("b", "waits for the lease", false, ticket.PriorityNormal)
	d.mode(tb.ID, "claim")
	d.start()
	back := d.awayAndBack()
	if _, err := run.ClearPause(d.p, "p", "b"); err != nil {
		t.Fatal(err)
	}
	d.clock.Advance(LeaseFor)
	if d.server.lease.Dispatching() {
		t.Error("the lease past its end, no renewal tried since, lets the daemon dispatch")
	}
	for range 3 {
		d.tick()
		d.clock.Advance(Tick)
	}
	if d.server.children.Count() != 0 || d.started(tb.ID) || d.server.lease.State() != LeaseSuspended {
		t.Fatalf("past the lease's end with the remote away: %d children, the lease %s\n%s", d.server.children.Count(), d.server.lease.State(), d.logged.String())
	}
	back()
	d.tick()
	if !d.server.children.Running(tb.ID) {
		t.Fatalf("the tick whose renewal landed did not start the ticket\n%s", d.logged.String())
	}
	d.finish(tb.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// After the lease is lost, while a child still runs, a tick still looks again
// at the run locks: a hand run's lock that frees then is said free.
func TestAfterALostLeaseATickStillLooksAtTheRunLocks(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c"}, 2)
	tb := d.file("b", "going", false, ticket.PriorityNormal)
	d.mode(tb.ID, "claim")
	hand := d.file("c", "run by hand", false, ticket.PriorityNormal)
	plantRecord(t, d.p, hand, leftRun, d.clock.Now(), func(r *ticket.RunRecord) { r.Unattended = false })
	l := startLiveRun(t, d.p, "c", leftRun, false)
	d.start()
	d.await("b's run to start", func() bool { return d.server.children.Running(tb.ID) })
	cOther := newClock()
	cOther.Advance(d.clock.Now().Sub(newClock().Now()) + LeaseFor)
	other := &Lease{Store: d.mayor.Repo, Machine: "host-b", PID: 9, Version: "t", Now: cOther.Now}
	if err := other.Take(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	d.clock.Advance(RenewEvery)
	d.tick()
	if d.server.lease.State() != LeaseLost {
		t.Fatalf("the lease after the other machine took it: %s\n%s", d.server.lease.State(), d.logged.String())
	}
	l.end(t)
	d.await("the hand run to end", l.ended)
	d.tick()
	if said(d.logged.String(), "the run lock is free", "builder=c", "run="+leftRun) != 1 {
		t.Errorf("the hand run's lock, freed after the lease was lost, was not said free:\n%s", d.logged.String())
	}
	d.end(tb.ID)
	select {
	case err := <-d.done:
		if !errors.Is(err, ErrLeaseLost) {
			t.Errorf("serve ended with: %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("serve did not end once its run had")
	}
}

// Where origin does not answer the records' fetch, the warning is said at each
// tick, and a ticket already ready in this machine's copy is started from it.
// The ticket reaches the copy while its Builder is paused here.
func TestATicketInThisMachinesCopyStartsWhileOriginIsAway(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	if err := run.SetPause(d.p, "p", run.Pause{Builder: "b", By: "mayor", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	tb := d.file("b", "in this machine's copy", false, ticket.PriorityNormal)
	d.mode(tb.ID, "claim")
	d.start()
	back := d.awayAndBack()
	if _, err := run.ClearPause(d.p, "p", "b"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		d.tick()
		if n := said(d.logged.String(), "fetch failed, working from the local copy"); n != i {
			t.Errorf("after %d ticks with origin away, the fetch's warning was said %d times", i, n)
		}
		h, err := ReadHolds(d.p, "p")
		must(t, err)
		if h.AfterHours == nil || h.AfterHours.HeldBack == nil || h.AfterHours.HeldBack.Why != holdUnpulled {
			t.Fatalf("after %d ticks with origin away the daemon wrote %+v", i, h.AfterHours)
		}
		testutil.SaysEach(t, "the fetch error", h.AfterHours.HeldBack.Fault, "fetch", d.remote)
	}
	d.await("the ticket to start from this machine's copy", func() bool { return d.started(tb.ID) })
	back()
	d.finish(tb.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// An owed gate-again and an urgent ready ticket on another repository, with one
// place free: the gate-again starts, and the ready ticket waits for the place.
func TestAnOwedGateAgainGoesBeforeAReadyTicket(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c"}, 1)
	owed := d.file("b", "owed a gate-again", false, ticket.PriorityNormal)
	d.failedRun(owed, "33333333-4444-4555-8666-000000000018", "Run failed at pull-request.")
	ready := d.file("c", "ready, and urgent", true, ticket.PriorityHigh)
	d.mode(owed.ID, "claim")
	d.mode(ready.ID, "claim")
	d.start()
	d.await("the gate-again's start", func() bool { return d.started(owed.ID) })
	if args, _ := os.ReadFile(filepath.Join(d.record, "args-"+owed.ID)); !strings.Contains(string(args), "--gate-again\n--unattended\n") {
		t.Errorf("the run started: %q", args)
	}
	d.tick()
	if d.started(ready.ID) || d.server.children.Running(ready.ID) {
		t.Fatalf("the ready ticket started before the gate-again owed\n%s", d.logged.String())
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A gate-again is owed by what its ticket's field says, whichever daemon owed it,
// and never by the daemon's memory or a comment's words: a daemon started over a
// failed ticket whose comment alone says one is owed starts nothing for it, and
// started again once the field names the run, it starts it.
func TestARestartedDaemonOwesNoGateAgainItsOwnMemoryDoesNot(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	const runID = "33333333-4444-4555-8666-000000000021"
	tk := d.file("b", "owed by the daemon before", false, ticket.PriorityNormal)
	d.failedRun(tk, runID, "retry 2 of 2 after run "+runID+" failed at pull-request: it did not go through (a gate-again is owed)")
	owes := func(run string) {
		t.Helper()
		if err := d.mayor.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := d.mayor.As(config.ActorSaasy, "").Update(context.Background(), tk.ID, "the debt", func(x *ticket.Ticket) error { x.GateAgainOwed = run; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	owes("")
	d.mode(tk.ID, "claim")
	d.start()
	d.tick()
	d.tick()
	if d.started(tk.ID) || len(d.server.owedTickets()) != 0 {
		t.Fatalf("a daemon started over a gate-again its comment alone says is owed: started %v, owed %v\n%s", d.started(tk.ID), d.server.owedTickets(), d.logged.String())
	}
	if err := d.stop(); err != nil {
		t.Fatal(err)
	}
	owes(runID)
	d.start()
	d.await("the gate-again that the ticket says is owed", func() bool { return d.started(tk.ID) })
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A child is held to the ticket's run_timeout over its Builder's, below it or
// above it, read at the pick, the Builder's where the ticket names none, and
// to nothing it says or keeps after: its bound stands once it has said its run
// ID, with this machine's copy of its record under a bound of its own, the
// backstop holding it to the pick's, and once it has printed its result.
func TestAChildsBoundIsReadAtThePick(t *testing.T) {
	remotes := map[string]string{"b": "git@example.invalid:o/b.git", "c": "git@example.invalid:o/c.git", "e": "git@example.invalid:o/e.git"}
	d := newDispatcherOn(t, []string{"b", "c", "e"}, remotes, 3)
	ctx := context.Background()
	toml := testutil.CharterHead("sv") + testutil.CharterBuilder("b", remotes["b"], "go") + "[builders.b.limits]\nrun_timeout = \"3h\"\n" +
		testutil.CharterBuilder("c", remotes["c"], "go") + "[builders.c.limits]\nrun_timeout = \"4h\"\n" +
		testutil.CharterBuilder("e", remotes["e"], "go") + "[builders.e.limits]\nrun_timeout = \"3h\"\n"
	testutil.CharterCommit(t, d.p.Charter("p"), map[string]string{"charter.toml": toml}, "the builders' limits")
	limited := func(builder, title string, limits config.Limits) *ticket.Ticket {
		t.Helper()
		tk, err := d.mayor.Update(ctx, d.file(builder, title, false, ticket.PriorityNormal).ID, "limits", func(x *ticket.Ticket) error { x.Limits = &limits; return nil })
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	tb := limited("b", "its own run_timeout", config.Limits{RunTimeout: config.Duration(2 * time.Hour)})
	tc := limited("c", "a limit, and no run_timeout", config.Limits{MaxTurns: 7})
	te := limited("e", "a run_timeout above its builder's", config.Limits{RunTimeout: config.Duration(5 * time.Hour)})
	want := map[string]time.Duration{tb.ID: 2 * time.Hour, tc.ID: 4 * time.Hour, te.ID: 5 * time.Hour}
	runs := map[string]string{tb.ID: "33333333-4444-4555-8666-000000000231", tc.ID: "33333333-4444-4555-8666-000000000232", te.ID: "33333333-4444-4555-8666-000000000233"}
	for _, tk := range []*ticket.Ticket{tb, tc, te} {
		d.script(tk.ID, runs[tk.ID])
		plantRecord(t, d.p, tk, runs[tk.ID], d.clock.Now(), nil)
	}
	d.start()
	children := map[string]*child{}
	d.await("the three runs to say their run IDs", func() bool {
		for _, c := range d.server.children.all() {
			if c.RunID() != "" {
				children[c.Ticket] = c
			}
		}
		return len(children) == 3
	})
	bounds := func(when string) {
		t.Helper()
		for id, c := range children {
			if c.Bound != want[id] {
				t.Errorf("%s, %s's child is held to %s, want %s", when, id, c.Bound, want[id])
			}
		}
	}
	bounds("once it said its run ID")
	for id, bound := range want {
		if said(d.logged.String(), "run started", "ticket="+id, "bound="+bound.String()) != 1 {
			t.Errorf("%s's start is not said with its bound %s:\n%s", id, bound, d.logged.String())
		}
	}
	d.clock.Advance(10*time.Minute + backstopGrace + time.Second)
	d.tick()
	if strings.Contains(d.logged.String(), "past its bound") {
		t.Errorf("the backstop held a child to its record's bound:\n%s", d.logged.String())
	}
	for _, tk := range []*ticket.Ticket{tb, tc, te} {
		result := fmt.Sprintf("{\n  \"run_id\": %q,\n  \"ticket\": %q,\n  \"status\": \"in_review\"\n}\n", runs[tk.ID], tk.ID)
		if err := os.WriteFile(filepath.Join(d.record, "result-"+tk.ID), []byte(result), 0o644); err != nil {
			t.Fatal(err)
		}
		d.end(tk.ID)
	}
	d.await("the three runs to end", func() bool { return d.server.children.Count() == 0 })
	bounds("once it printed its result")
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// While the program file is stale no child starts, at any tick; once the file
// is back as it was read, that it is the daemon's own again is said once, and
// the ticket that waited starts in that tick.
func TestAStaleProgramFileStartsNothingUntilItIsBack(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	d.start()
	was, err := os.ReadFile(d.program)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.program, append(was, "# another build\n"...), 0o755); err != nil {
		t.Fatal(err)
	}
	tb := d.file("b", "waits for the program file", false, ticket.PriorityNormal)
	d.mode(tb.ID, "claim")
	for range 3 {
		d.tick()
	}
	if d.server.children.Count() != 0 || d.started(tb.ID) {
		t.Fatalf("a child started from a stale program file\n%s", d.logged.String())
	}
	if err := os.WriteFile(d.program, was, 0o755); err != nil {
		t.Fatal(err)
	}
	d.tick()
	if !d.server.children.Running(tb.ID) {
		t.Fatalf("the ticket did not start at the tick the program file was back\n%s", d.logged.String())
	}
	d.tick()
	if n := said(d.logged.String(), "saasy's own program file is again the one this daemon started from"); n != 1 {
		t.Errorf("the program file back was said %d times:\n%s", n, d.logged.String())
	}
	d.finish(tb.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Several wakes during one tick make exactly one more tick: the signals are
// coalesced into the daemon's one wake (coalesce), which its loop takes once
// the tick is done. The signals come as signal.Notify hands them on, dropped
// where the channel is full.
func TestSeveralWakesDuringATickMakeOneMoreTick(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	woken, wake := make(chan os.Signal, 1), make(chan struct{}, 1)
	go coalesce(woken, wake)
	t.Cleanup(func() { close(woken) })
	d.opts.Wake = wake
	var ticks atomic.Int32
	var holding atomic.Bool
	release := make(chan struct{})
	after := d.opts.afterTick
	d.opts.afterTick = func() {
		ticks.Add(1)
		if holding.Load() {
			<-release
		}
		after()
	}
	d.start()
	holding.Store(true)
	d.ticker.ticks <- d.clock.Now()
	d.await("the tick to be held open", func() bool { return ticks.Load() == 2 })
	for range 5 {
		select {
		case woken <- servelock.WakeSignal:
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.await("the wakes to be taken", func() bool { return len(woken) == 0 && len(wake) == 1 })
	time.Sleep(100 * time.Millisecond)
	holding.Store(false)
	release <- struct{}{}
	<-d.ticker.done
	select {
	case <-d.ticker.done:
	case <-time.After(30 * time.Second):
		t.Fatal("the wakes during the tick made no tick after it")
	}
	select {
	case <-d.ticker.done:
		t.Fatal("the wakes during the tick made a second tick after it")
	case <-time.After(time.Second):
	}
	if n := ticks.Load(); n != 3 {
		t.Errorf("%d ticks, want the first, the one held open, and one more", n)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// The charter's hold is said again when its reason changes, and once while it
// stays the same.
func TestTheCharterHoldIsSaidAgainWhenItsReasonChanges(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	d.start()
	tb := d.file("b", "held by the charter", false, ticket.PriorityNormal)
	d.mode(tb.ID, "claim")
	charter := d.p.Charter("p")
	for _, name := range []string{"README.md", "NOTES.md"} {
		if err := os.WriteFile(filepath.Join(charter, name), []byte("not committed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		d.tick()
		d.tick()
	}
	log := d.logged.String()
	if said(log, "the charter holds every dispatch until it is mended") != 2 || said(log, "the charter holds every dispatch", "NOTES.md") != 1 {
		t.Errorf("the charter's hold, its reason changed once, was said %d times:\n%s", said(log, "the charter holds every dispatch"), log)
	}
	if d.started(tb.ID) {
		t.Error("a ticket started under the charter's hold")
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}
