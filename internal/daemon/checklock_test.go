package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// checkHolder is a call of the check's of another project, by the process pid,
// on a ticket's check since since, with an hour to go.
func checkHolder(pid int, since time.Time) run.FailToPassHolder {
	return run.FailToPassHolder{Project: "other", Work: run.WorkCheck, Ticket: "ex-1111111", Process: pid, Since: since.UTC(), Until: since.UTC().Add(time.Hour)}
}

// holdCheckLock holds the machine's lock of the fail-to-pass check with text in
// its file, as a call of the check's does, until release.
func holdCheckLock(t *testing.T, p config.Paths, text string) (release func()) {
	t.Helper()
	f, err := os.OpenFile(p.FailToPassLock(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	writeCheckLock(t, p, text)
	return func() { f.Close() }
}

// writeCheckLock writes text into the lock's file in place, held or not.
func writeCheckLock(t *testing.T, p config.Paths, text string) {
	t.Helper()
	if err := os.WriteFile(p.FailToPassLock(), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// holderLine is h as the lock's file holds it.
func holderLine(t *testing.T, h run.FailToPassHolder) string {
	t.Helper()
	raw, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "\n"
}

// While the lock is held, by a call of another project's or by nobody named, a
// tick stops before it reads the tickets to pick from, writes nothing on the
// ticket that waits, and tries none; once the lock is free the tick goes on to
// the charter. The wait is said once for each piece of work, and its end once.
func TestATickStartsNothingWhileACheckHoldsTheMachinesLock(t *testing.T) {
	for name, named := range map[string]bool{"named": true, "not named": false} {
		p, svc := recordsWithoutGit(t)
		s, clk, logged := daemonOver(t, p, svc)
		s.cap = 2
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "waits"})
		if err != nil {
			t.Fatal(err)
		}
		h, text := checkHolder(os.Getpid(), clk.Now()), ""
		if named {
			text = holderLine(t, h)
		}
		release := holdCheckLock(t, p, text)
		for range 3 {
			s.dispatch(t.Context())
		}
		if s.charterSaid != "" || s.children.Count() != 0 || len(s.waiting()) != 0 || len(s.standing) != 0 {
			t.Errorf("%s: the tick went on to the pick: charter %q, waiting %v, judged %v", name, s.charterSaid, s.waiting(), s.standing)
		}
		// A wait for nobody named, and the end of each wait, say the lock alone.
		byLock := func() int { return countLines(logged.String(), "level=INFO", "lock="+p.FailToPassLock()) }
		waiting, want := run.FailToPassHolder{}, 1
		if named {
			waiting, want = run.FailToPassHolder{Project: "other", Work: run.WorkCheck, Ticket: "ex-1111111"}, 0
			if countLines(logged.String(), "level=INFO", "project=other", "work=check", "ticket=ex-1111111") != 1 {
				t.Errorf("the wait was not said once with the project, the work, and the ticket:\n%s", logged.String())
			}
		}
		if got := s.check.waiting; got == nil || *got != waiting || byLock() != want {
			t.Errorf("%s: the daemon waits for %+v:\n%s", name, got, logged.String())
		}
		if named {
			h.Work, h.Ticket = run.WorkMachineTest, "ex-2222222"
			writeCheckLock(t, p, holderLine(t, h))
			s.dispatch(t.Context())
			s.dispatch(t.Context())
			if countLines(logged.String(), "level=INFO", `work="machine test"`, "ticket=ex-2222222") != 1 {
				t.Errorf("the next piece of work was not said once:\n%s", logged.String())
			}
		}
		release()
		s.dispatch(t.Context())
		s.dispatch(t.Context())
		if s.charterSaid == "" {
			t.Errorf("%s: with the lock free the tick did not go on to the charter:\n%s", name, logged.String())
		}
		if s.check.waiting != nil || byLock() != want+1 {
			t.Errorf("%s: with the lock free the daemon waits for %+v, and the end of the wait is not said once:\n%s", name, s.check.waiting, logged.String())
		}
		if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Version != tk.Version || len(got.Comments) != 0 {
			t.Errorf("%s: the ticket that waited was written: %+v, %v", name, got, err)
		}
	}
}

// A check that begins once the tick has looked at the lock, which here is
// before the pick, holds back a start of every kind: a run, a gate-again, a new
// shadow, and a shadow that is continued. Each is left as a tick that waited
// from its beginning leaves it, the reason it stood for before among it: not
// judged, not tried, not told, and owed still. The wait is said once, and the
// first tick once the lock is free starts it.
func TestACheckThatBeginsAfterTheFirstLookHoldsBackEveryKindOfStart(t *testing.T) {
	const real, shadow = "77777777-8888-4999-8aaa-bbbbbbbbbbd1", "77777777-8888-4999-8aaa-bbbbbbbbbbd2"
	ticket.SetShadowWaiting(run.ShadowWaiting)
	shadowed := func(w *waitWorld) *ticket.Ticket {
		tk, rec := w.markedFor("shadowed", "host-b", real)
		w.step(tk.ID, rec, ticket.StatusClaimed, ticket.StatusInReview)
		return tk
	}
	for name, row := range map[string]struct {
		owe  func(w *waitWorld) *ticket.Ticket
		form []string
	}{
		"a run": {func(w *waitWorld) *ticket.Ticket { return w.file("e", "ready", false) }, nil},
		"a gate-again": {func(w *waitWorld) *ticket.Ticket {
			tk := failedAt(t, w.s.o.Paths, w.svc, "e", "owed a gate-again", real)
			w.s.owe(tk.ID)
			return tk
		}, []string{"--gate-again"}},
		"a new shadow": {shadowed, []string{"--shadow", "c"}},
		"a continued shadow": {func(w *waitWorld) *ticket.Ticket {
			tk := shadowed(w)
			rec := &ticket.RunRecord{RunID: shadow, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptShadow, Level: 3, StartedAt: w.clk.Now(), Machine: "host-a",
				BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: real, Branch: "shadow/c/" + tk.ID, BaseCommit: strings.Repeat("a", 40)}}
			askedWithCommits(rec)
			if err := w.svc.As(config.ActorSaasy, shadow).WriteRun(t.Context(), rec); err != nil {
				t.Fatal(err)
			}
			if _, err := w.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, "the answer"); err != nil {
				t.Fatal(err)
			}
			return tk
		}, []string{"--shadow", "c"}},
	} {
		w := newWaitWorld(t)
		record := standIn(t, w.s)
		tk := row.owe(w)
		key := keyOf(tk.ID, slices.Contains(row.form, "--shadow"))
		w.hold(HoldWindow, w.clk.Now().Add(time.Hour))
		w.tick()
		w.clk.Advance(2 * time.Hour)
		before := w.said(tk.ID)
		why := w.s.standing[key]
		if why == nil || !why.said {
			t.Fatalf("%s: held by its account, its reason is %+v", name, why)
		}
		stood := *why
		stood.judged = false // the mark of the tick that judged it alone
		release := holdCheckLock(t, w.s.o.Paths, holderLine(t, checkHolder(os.Getpid(), w.clk.Now())))
		w.tick()
		w.tick()
		if w.s.children.Count() != 0 || len(w.s.waiting()) != 0 || w.s.standing[key] == nil || *w.s.standing[key] != stood || !slices.Equal(w.said(tk.ID), before) {
			t.Errorf("%s beside the check: %d children, waiting %v, its reason %+v, said %q\n%s", name, w.s.children.Count(), w.s.waiting(), w.s.standing[key], w.said(tk.ID), w.logged.String())
		}
		if n := countLines(w.logged.String(), "project=other", "work=check"); n != 1 {
			t.Errorf("%s: the wait was said %d times\n%s", name, n, w.logged.String())
		}
		release()
		w.tick()
		await(t, w.logged, name+" once the check was over", func() bool { return argsOf(record, tk.ID) != "" })
		args := strings.Fields(argsOf(record, tk.ID))
		if got := slices.Contains(args, "--gate-again"); got != slices.Contains(row.form, "--gate-again") || slices.Contains(args, "--shadow") != slices.Contains(row.form, "--shadow") {
			t.Errorf("%s was started as %v", name, args)
		}
	}
}

// writes is a log's writer that a test looks at each line by.
type writes func(line string)

func (w writes) Write(p []byte) (int, error) { w(string(p)); return len(p), nil }

// A check that begins between two starts of a tick holds back the second and
// all after it, a run and a shadow here, though it ends within the tick; what
// the tick judged before stands. The next tick starts them.
func TestACheckThatBeginsBetweenTwoStartsOfATickHoldsBackTheRest(t *testing.T) {
	w := newWaitWorld(t)
	record := standIn(t, w.s)
	unregistered := w.file("g", "its Builder unregistered", false)
	first, second := w.file("e", "first", false), w.file("f", "second", false)
	marked, rec := w.markedFor("shadowed", "host-b", "77777777-8888-4999-8aaa-bbbbbbbbbbd3")
	w.step(marked.ID, rec, ticket.StatusClaimed, ticket.StatusInReview)
	var release func()
	starts, waits := 0, 0
	w.s.log = slog.New(slog.NewTextHandler(writes(func(line string) {
		switch {
		case strings.Contains(line, "pid="):
			if starts++; starts == 1 {
				release = holdCheckLock(t, w.s.o.Paths, holderLine(t, checkHolder(os.Getpid(), w.clk.Now())))
			}
		case strings.Contains(line, "project=other"):
			waits++
			release()
		}
	}), nil))
	w.tick()
	if n := w.s.children.Count(); n != 1 || starts != 1 || waits != 1 {
		t.Fatalf("a tick beside a check that began after its first start: %d children, %d starts, %d waits said", n, starts, waits)
	}
	if said := w.said(unregistered.ID); len(said) != 1 {
		t.Errorf("a turn judged before the check began was said %q", said)
	}
	await(t, w.logged, "the first start", func() bool { return argsOf(record, first.ID) != "" })
	w.tick()
	await(t, w.logged, "the rest at the next tick", func() bool { return argsOf(record, second.ID) != "" && argsOf(record, marked.ID) != "" })
}

// The rest of the tick goes on while the lock is held: a ticket whose run is
// past its bound on any machine is failed, and a merged pull request's ticket
// is done, each due at the tick that waits and not before. The project's pause
// is asked first, so a paused tick waits for no check.
func TestTheRestOfTheTickGoesOnWhileRunsWaitForACheck(t *testing.T) {
	w := newPollWorld(t)
	holdCheckLock(t, w.p, holderLine(t, checkHolder(os.Getpid(), w.clk.Now())))
	overdue, _ := hungRun(t, w.p, w.svc)
	merged := w.inReview("merged", pollRunA, pollPR)
	tick := func(when string, waits bool, first, second string) {
		t.Helper()
		w.s.dispatch(t.Context())
		if a, b := w.ticket(overdue.ID).Status, w.ticket(merged.ID).Status; (w.s.check.waiting != nil) != waits || a != first || b != second {
			t.Fatalf("%s: the daemon waits for %+v, the run's ticket is %s and the pull request's %s\n%s", when, w.s.check.waiting, a, b, w.logged.String())
		}
	}
	if _, err := w.svc.Pause(t.Context(), "the vendor is down"); err != nil {
		t.Fatal(err)
	}
	tick("paused, with nothing due", false, ticket.StatusInProgress, ticket.StatusInReview)
	if _, err := w.svc.Unpause(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.gh.set(pulls7, pullJSON(7, "closed", true, `,"merged_at":"2026-10-12T10:00:00Z","merged_by":{"login":"mayor"}`))
	w.clk.Advance(72 * time.Hour)
	tick("beside the check, with both due", true, ticket.StatusFailed, ticket.StatusDone)
}

// A lock that names nobody is warned of once it has been so for ten minutes on
// end, once, with its path and the command that finds its process. A look that
// finds it named, or free, begins the ten minutes again.
func TestALockThatNamesNobodyIsWarnedOfOnceAfterTenMinutes(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	waits := func(after time.Duration, want int) {
		t.Helper()
		clk.Advance(after)
		if !s.waitsForCheck() {
			t.Error("a lock held by nobody named holds nothing back")
		}
		if n := countLines(logged.String(), "level=WARN", "lock="+p.FailToPassLock(), "find_it_with=", "lsof"); n != want || s.check.warned != (want > 0) {
			t.Errorf("warned %d times, want %d:\n%s", n, want, logged.String())
		}
	}
	release := holdCheckLock(t, p, "")
	waits(0, 0)
	waits(10*time.Minute-time.Second, 0)
	writeCheckLock(t, p, holderLine(t, checkHolder(os.Getpid(), clk.Now())))
	waits(time.Second, 0)
	writeCheckLock(t, p, "no holder's line")
	waits(time.Minute, 0)
	waits(10*time.Minute-time.Second, 0)
	release()
	if s.waitsForCheck() {
		t.Error("a free lock holds runs back")
	}
	holdCheckLock(t, p, "")
	waits(time.Second, 0)
	waits(10*time.Minute-time.Second, 0)
	waits(time.Second, 1)
	waits(time.Hour, 1)
}

// A lock that cannot be looked at, here a folder at its place, holds nothing
// back, and is said once until why changes, and again once it was looked at in
// between.
func TestALockThatCannotBeLookedAtHoldsNoRunBackAndIsSaidOnce(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	folder := func() {
		t.Helper()
		if err := os.Mkdir(p.FailToPassLock(), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	folder()
	for want := 1; want <= 3; want++ {
		for range 3 {
			if s.waitsForCheck() {
				t.Fatal("a lock that cannot be looked at holds runs back")
			}
		}
		if n := countLines(logged.String(), "level=WARN", "why=", p.FailToPassLock()); n != want || s.check.unread == "" {
			t.Fatalf("said %d times, want %d:\n%s", n, want, logged.String())
		}
		if err := os.Remove(p.FailToPassLock()); err != nil {
			t.Fatal(err)
		}
		switch want {
		case 1:
			// Another reason, with no look between that could.
			if err := os.Symlink(t.TempDir(), p.FailToPassLock()); err != nil {
				t.Fatal(err)
			}
		case 2:
			if s.waitsForCheck() {
				t.Error("a lock that is not there holds runs back")
			}
			folder()
		}
	}
}

// serve status looks at the lock itself where a daemon of this machine holds
// the lease: it names the project, written out, the work, the ticket, since
// when and until when, and the lock's path, or says that nobody is named; and
// one warning where the lock cannot be looked at. The JSON has it under a key
// of its own. A free lock, another machine's lease, and none say nothing.
func TestServeStatusSaysTheCheckRunsWaitFor(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	now := newClock().Now()
	ours := LeaseStatus{Held: true, Holder: &LeaseBlob{Machine: "host-a", PID: 1}}
	says := func(lease LeaseStatus) (text string, wait map[string]any) {
		t.Helper()
		st := serveStatus(lease, p, "p", "host-a", now)
		var out bytes.Buffer
		printCheckWait(&out, cli.Palette{}, st.Check, now)
		raw, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		var all map[string]any
		if err := json.Unmarshal(raw, &all); err != nil {
			t.Fatal(err)
		}
		wait, _ = all["fail_to_pass_wait"].(map[string]any)
		return out.String(), wait
	}
	silent := func(name string, lease LeaseStatus) {
		t.Helper()
		if text, wait := says(lease); text != "" || wait != nil {
			t.Errorf("%s: %q, %v", name, text, wait)
		}
	}
	has := func(name, text string, facts ...string) {
		t.Helper()
		if strings.Count(text, "\n") != 1 {
			t.Errorf("%s is not one line: %q", name, text)
		}
		for _, fact := range facts {
			if !strings.Contains(text, fact) {
				t.Errorf("%s lacks %q: %q", name, fact, text)
			}
		}
	}

	silent("no lock file", ours)
	h := checkHolder(os.Getpid(), now)
	h.Project = "other" + string(rune(0x1b)) + "[2J"
	release := holdCheckLock(t, p, holderLine(t, h))
	text, wait := says(ours)
	has("a named holder", text, `project other\u{001b}[2J`, workSaid(run.WorkCheck), "ticket ex-1111111", "since "+h.Since.Format(time.RFC3339), "until "+h.Until.Format(time.RFC3339), p.FailToPassLock())
	holder, _ := wait["holder"].(map[string]any)
	if wait["lock"] != p.FailToPassLock() || holder["project"] != h.Project || holder["work"] != string(run.WorkCheck) || holder["ticket"] != h.Ticket {
		t.Errorf("the JSON of a named holder: %v", wait)
	}
	if strings.Contains(text, "past") {
		t.Errorf("a holder inside its time: %q", text)
	}
	now = h.Until.Add(time.Second)
	text, _ = says(ours)
	has("a holder past its time", text, h.Until.Format(time.RFC3339), "past")
	silent("another machine's lease", LeaseStatus{Held: true, Holder: &LeaseBlob{Machine: "host-b", PID: 1}})
	silent("a lease that ran out", LeaseStatus{Held: true, Expired: true, Holder: ours.Holder})
	silent("no lease", LeaseStatus{})

	writeCheckLock(t, p, "")
	text, wait = says(ours)
	has("a holder not named", text, "does not say whose", p.FailToPassLock(), "lsof")
	if _, named := wait["holder"]; named || strings.Contains(text, "project") || wait["lock"] != p.FailToPassLock() || wait["unread"] != nil {
		t.Errorf("the JSON of a holder not named: %v", wait)
	}
	release()
	silent("a free lock", ours)

	if err := os.Remove(p.FailToPassLock()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p.FailToPassLock(), 0o700); err != nil {
		t.Fatal(err)
	}
	text, wait = says(ours)
	has("a lock not to be looked at", text, "warning: ", p.FailToPassLock())
	if wait["unread"] == nil {
		t.Errorf("the JSON of a lock not to be looked at: %v", wait)
	}
}

// The command that finds the lock's holder is one a shell takes as it stands.
func TestTheCommandThatFindsTheLocksHolderIsQuotedForAShell(t *testing.T) {
	for path, want := range map[string]string{"/a/b.lock": "lsof /a/b.lock", "/a b/$HOME`.lock": "lsof '/a b/$HOME`.lock'"} {
		if got := findHolder(path); got != want {
			t.Errorf("for %s: %s, want %s", path, got, want)
		}
	}
}

// The project's name in the lock is another process's word: the line on the
// wait and the line on the stop write it out.
func TestTheProjectTheLockNamesIsWrittenOutInTheLog(t *testing.T) {
	w := newStuckWorld(t, os.Getpid())
	w.h.Project = "other" + string(rune(0x1b)) + "[2J"
	writeCheckLock(t, w.s.o.Paths, holderLine(t, w.h))
	w.clk.Advance(5 * time.Minute)
	w.s.waitsForCheck()
	w.s.stopStuckCheck()
	if n := countLines(w.logged.String(), "work=check", `u{001b}[2J`); n != 2 || len(w.sent) != 1 {
		t.Errorf("the name is written out in %d lines, want 2:\n%s", n, w.logged.String())
	}
}

// Each piece of work the lock can name has words of its own for a person.
func TestEachWorkTheLockNamesHasItsWords(t *testing.T) {
	for work, fact := range map[run.FailToPassWork]string{run.WorkLook: "due", run.WorkMachineTest: "machine test", run.WorkCheck: "merged ticket"} {
		if said := workSaid(work); !strings.Contains(said, fact) || said == string(work) {
			t.Errorf("%s is said as %q", work, said)
		}
	}
}

// notingGroup starts a process group of the test's own, its leader and a second
// member, which each note a stop signal and go on, for about a minute. It
// reports the group's number, how many stop signals the two noted, and whether
// both have ended.
func notingGroup(t *testing.T) (pgid int, stops func() int, ended func() bool) {
	t.Helper()
	noted := filepath.Join(t.TempDir(), "noted")
	const member = `trap 'echo stop >> "$0"' TERM; echo up >> "$0"; n=0; while [ $n -lt 1200 ]; do sleep 0.05; n=$((n+1)); done`
	cmd := exec.Command("/bin/sh", "-c", "("+member+") & "+member, noted)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid = cmd.Process.Pid
	// The leader is waited for here alone, and its group is signalled only
	// before that: once it was, the number may be another group's.
	reaped := false
	reap := func(options int) bool {
		if !reaped {
			got, err := syscall.Wait4(pgid, nil, options, nil)
			reaped = got == pgid || errors.Is(err, syscall.ECHILD)
		}
		return reaped
	}
	t.Cleanup(func() {
		if !reap(syscall.WNOHANG) {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
		for !reap(0) {
		}
	})
	count := func(what string) int {
		raw, _ := os.ReadFile(noted)
		return strings.Count(string(raw), what+"\n")
	}
	for deadline := time.Now().Add(10 * time.Second); count("up") < 2; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the process group did not start")
		}
	}
	stops = func() int { return count("stop") }
	ended = func() bool { return reap(syscall.WNOHANG) && errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) }
	return pgid, stops, ended
}

// notedProcs is a process table that notes each look at a process.
type notedProcs struct {
	processTable
	note func(string)
}

func (p notedProcs) facts(pid int) (procFacts, error) {
	p.note("table")
	return p.processTable.facts(pid)
}

// noteWriter is a log that notes each line.
type noteWriter struct {
	io.Writer
	note func(string)
}

func (w noteWriter) Write(p []byte) (int, error) {
	w.note("line")
	return w.Writer.Write(p)
}

// stuckWorld is a daemon whose machine's lock is held by a call of another
// project's, h, by the process pgid: taken an hour ago, its latest end now.
// table is what the kernel's table says of the process, and free lets go of the
// lock. sent are the signals the daemon sent to the process's group, which send
// answers in the system's place, and which reach nobody but by it.
type stuckWorld struct {
	s      *server
	clk    *clock
	logged *lockedLog
	h      run.FailToPassHolder
	table  fakeProcs
	free   func()
	sent   []syscall.Signal
	send   func(syscall.Signal) error
}

func newStuckWorld(t *testing.T, pgid int) *stuckWorld {
	t.Helper()
	w := &stuckWorld{send: func(syscall.Signal) error { return nil }}
	look, send := stuckRelook, sendToGroup
	t.Cleanup(func() { stuckRelook, sendToGroup = look, send })
	stuckRelook = func() {}
	sendToGroup = func(to int, sig syscall.Signal) error {
		w.sent = append(w.sent, sig)
		if to != pgid {
			t.Errorf("%s was sent to group %d, and the lock names %d", sig, to, pgid)
		}
		return w.send(sig)
	}
	p, svc := recordsWithoutGit(t)
	w.s, w.clk, w.logged = daemonOver(t, p, svc)
	w.h = checkHolder(pgid, w.clk.Now().Add(-time.Hour))
	w.table = fakeProcs{pgid: {PID: pgid, PPID: 1, PGID: pgid, RUID: os.Getuid(), EUID: os.Getuid(), Started: w.h.Since.Add(-time.Second)}}
	w.s.procs = w.table
	w.free = holdCheckLock(t, p, holderLine(t, w.h))
	return w
}

// change changes what the table says of the holder's process.
func (w *stuckWorld) change(to func(*procFacts)) {
	f := w.table[w.h.Process]
	to(&f)
	w.table[w.h.Process] = f
}

// A call that still holds the lock five minutes past its latest end gets the
// stop signal to its whole group, once, and is killed at the first tick five
// minutes after that. The ticks are those of a daemon that has lost its lease,
// which start nothing.
func TestAStuckCheckIsStoppedFiveMinutesPastItsTimeAndKilledFiveMinutesLater(t *testing.T) {
	pgid, stops, ended := notingGroup(t)
	system := sendToGroup
	w := newStuckWorld(t, pgid)
	w.send = func(sig syscall.Signal) error { return system(pgid, sig) }
	w.s.lease = newLease(newFakeStore(), "host-a", w.clk)
	w.s.lease.Log = w.s.log
	if err := w.s.lease.Take(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	w.s.lease.state = LeaseLost
	tick := func(after time.Duration) {
		t.Helper()
		w.clk.Advance(after)
		if err := w.s.tick(t.Context()); !errors.Is(err, ErrLeaseLost) {
			t.Fatalf("the tick: %v", err)
		}
	}
	// The signals sent, and as many lines that name the work and its process.
	stop, kill := []string{"level=WARN", "signal=terminated"}, []string{"level=ERROR", "signal=killed"}
	names := []string{"project=other", "work=check", "ticket=ex-1111111", "pid=" + strconv.Itoa(pgid)}
	says := func(when string, want ...syscall.Signal) {
		t.Helper()
		stopped, killed := countLines(w.logged.String(), append(stop, names...)...), countLines(w.logged.String(), append(kill, names...)...)
		if !slices.Equal(w.sent, want) || stopped+killed != len(want) || stopped != min(len(want), 1) {
			t.Fatalf("%s: sent %v, want %v; said %d stops and %d kills\n%s", when, w.sent, want, stopped, killed, w.logged.String())
		}
	}
	tick(5*time.Minute - time.Second)
	says("inside the grace")
	tick(time.Second)
	says("past the grace", syscall.SIGTERM)
	await(t, w.logged, "the stop signal in each of the group's two processes", func() bool { return stops() == 2 })
	tick(5*time.Minute - time.Second)
	says("inside the five minutes", syscall.SIGTERM)
	if ended() || stops() != 2 {
		t.Fatalf("inside the five minutes the group ended %v and noted %d stops", ended(), stops())
	}
	tick(time.Second)
	says("past the five minutes", syscall.SIGTERM, syscall.SIGKILL)
	await(t, w.logged, "the kill of the whole group", ended)
}

// A killed call whose process still stands, and which holds the lock still, is
// killed once.
func TestAStuckCheckThatOutlivesItsKillIsNotKilledAgain(t *testing.T) {
	w := newStuckWorld(t, os.Getpid())
	for range 5 {
		w.clk.Advance(5 * time.Minute)
		w.s.stopStuckCheck()
	}
	if !slices.Equal(w.sent, []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL}) || !w.s.check.stopped.killed {
		t.Errorf("a call that outlives its kill was sent %v", w.sent)
	}
}

// The signal is the next thing after the table's answer on the process, for the
// stop signal as for the kill, and its line comes after it. The stop's time,
// from which the kill is counted, is that of a signal that has gone out.
func TestAStuckChecksSignalGoesOutBeforeAnythingIsSaidOfIt(t *testing.T) {
	w := newStuckWorld(t, os.Getpid())
	var did []string
	note := func(what string) { did = append(did, what) }
	w.s.procs = notedProcs{w.table, note}
	w.s.log = slog.New(slog.NewTextHandler(noteWriter{w.logged, note}, nil))
	stuckRelook = func() { note("second look") }
	w.send = func(sig syscall.Signal) error {
		note(sig.String())
		w.clk.Advance(time.Minute)
		return nil
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		did = nil
		w.clk.Advance(5 * time.Minute)
		w.s.stopStuckCheck()
		if want := []string{"second look", "table", sig.String(), "line"}; !slices.Equal(did, want) {
			t.Errorf("around %s: %v, want %v", sig, did, want)
		}
		if l := w.s.check.stopped; l == nil || sig == syscall.SIGTERM && !l.at.Equal(w.clk.Now()) {
			t.Fatalf("the stop is kept as %+v, and its signal had gone out at %s", l, w.clk.Now())
		}
	}
}

// A signal that the system refuses is said once with its error and counts as
// not sent: the next tick tries it again, and the kill is counted from the stop
// signal that went out. A group gone by then is no error, and is not said.
func TestAStuckChecksRefusedSignalIsTriedAgainAtTheNextTick(t *testing.T) {
	w := newStuckWorld(t, os.Getpid())
	var answer error
	w.send = func(syscall.Signal) error { return answer }
	w.clk.Advance(5 * time.Minute)
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		w.sent = nil
		answer = syscall.EPERM
		for range 3 {
			w.s.stopStuckCheck()
			w.clk.Advance(5 * time.Minute)
		}
		if n := countLines(w.logged.String(), "level=WARN", "signal="+sig.String(), syscall.EPERM.Error(), "project=other"); n != 1 || !slices.Equal(w.sent, []syscall.Signal{sig, sig, sig}) {
			t.Errorf("%s refused at three ticks: sent %v, said %d times\n%s", sig, w.sent, n, w.logged.String())
		}
		if l := w.s.check.stopped; sig == syscall.SIGTERM && l != nil || sig == syscall.SIGKILL && (l == nil || l.killed) {
			t.Fatalf("%s, refused, counts as sent: %+v", sig, l)
		}
		was := w.logged.String()
		answer = syscall.ESRCH
		w.s.stopStuckCheck()
		if w.logged.String() != was {
			t.Errorf("a group gone by its %s is said:\n%s", sig, strings.TrimPrefix(w.logged.String(), was))
		}
		answer = nil
		w.s.stopStuckCheck()
		if l := w.s.check.stopped; l == nil || l.killed != (sig == syscall.SIGKILL) || sig == syscall.SIGTERM && !l.at.Equal(w.clk.Now()) {
			t.Fatalf("%s, taken at last, does not count as sent now: %+v", sig, l)
		}
		w.clk.Advance(5 * time.Minute)
	}
}

// The two looks at the lock that a signal needs are apart in time: a call names
// itself, and a daemon's mark ends, within it.
func TestTheTwoLooksBeforeAStuckChecksSignalAreApartInTime(t *testing.T) {
	was := time.Now()
	stuckRelook()
	if apart := time.Since(was); apart < 50*time.Millisecond {
		t.Errorf("the two looks are %s apart", apart)
	}
}

// A holder whose process the kernel's table does not confirm is never
// signalled: gone, ended, another user's, leading no group, or started more
// than 5 seconds after the lock's time. It is said once, with whose it is and
// how a person finds what holds the lock.
func TestAStuckChecksProcessThatIsNotConfirmedIsNeverSignalled(t *testing.T) {
	// Each by the fact that its reason holds.
	for name, change := range map[string]func(*stuckWorld){
		"is gone":            func(w *stuckWorld) { delete(w.table, w.h.Process) },
		"has ended":          func(w *stuckWorld) { w.change(func(f *procFacts) { f.Zombie = true }) },
		"not this user's":    func(w *stuckWorld) { w.change(func(f *procFacts) { f.EUID++ }) },
		"not lead its own":   func(w *stuckWorld) { w.change(func(f *procFacts) { f.PGID++ }) },
		"after the lock was": func(w *stuckWorld) { w.change(func(f *procFacts) { f.Started = w.h.Since.Add(6 * time.Second) }) },
	} {
		w := newStuckWorld(t, os.Getpid())
		change(w)
		for range 3 {
			w.clk.Advance(10 * time.Minute)
			w.s.stopStuckCheck()
		}
		says := countLines(w.logged.String(), "level=WARN", "project=other", "work=check", "ticket=ex-1111111", "pid="+strconv.Itoa(os.Getpid()), "lock="+w.s.o.Paths.FailToPassLock(), "lsof", name)
		if len(w.sent) != 0 || w.s.check.stopped != nil || says != 1 || countLines(w.logged.String(), "level=") != 1 {
			t.Errorf("%s: sent %v, stopped %+v, said %d times\n%s", name, w.sent, w.s.check.stopped, says, w.logged.String())
		}
	}
	// The control: one that started 5 seconds after the lock's time is
	// confirmed still.
	w := newStuckWorld(t, os.Getpid())
	w.change(func(f *procFacts) { f.Started = w.h.Since.Add(5 * time.Second) })
	w.clk.Advance(10 * time.Minute)
	w.s.stopStuckCheck()
	if !slices.Equal(w.sent, []syscall.Signal{syscall.SIGTERM}) {
		t.Errorf("a process confirmed was sent %v", w.sent)
	}
}

// The kill needs the very process that got the stop signal, by its start: one
// that took its number is left alone.
func TestAStuckCheckIsKilledOnlyAsTheProcessThatWasStopped(t *testing.T) {
	w := newStuckWorld(t, os.Getpid())
	w.clk.Advance(5 * time.Minute)
	w.s.stopStuckCheck()
	w.change(func(f *procFacts) { f.Started = f.Started.Add(time.Second) })
	w.clk.Advance(5 * time.Minute)
	w.s.stopStuckCheck()
	w.s.stopStuckCheck()
	if n := countLines(w.logged.String(), "level=WARN", "why=", "not the one that got the stop signal", "project=other"); n != 1 || w.s.check.stopped.killed || len(w.sent) != 1 {
		t.Errorf("another process under the number: said %d times, sent %v\n%s", n, w.sent, w.logged.String())
	}
	w.change(func(f *procFacts) { f.Started = f.Started.Add(-time.Second) })
	w.s.stopStuckCheck()
	if !slices.Equal(w.sent, []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL}) {
		t.Errorf("the process that was stopped was sent %v", w.sent)
	}
}

// Right before each signal, the stop signal and the kill, the lock is read
// again: one that is another call's by then, or free, or whose call has more
// time by then, has nobody signalled. The next call gets a stop signal of its
// own, and no kill for the last one's.
func TestTheLockIsReadAgainBeforeAStuckCheckIsSignalled(t *testing.T) {
	for name, change := range map[string]func(w *stuckWorld){
		"another call's": func(w *stuckWorld) {
			next := w.h
			next.Since = next.Since.Add(time.Minute)
			writeCheckLock(t, w.s.o.Paths, holderLine(t, next))
		},
		"free": func(w *stuckWorld) { w.free() },
		"with more time": func(w *stuckWorld) {
			longer := w.h
			longer.Until = longer.Until.Add(time.Hour)
			writeCheckLock(t, w.s.o.Paths, holderLine(t, longer))
		},
	} {
		for _, before := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
			w := newStuckWorld(t, os.Getpid())
			w.clk.Advance(5 * time.Minute)
			if before == syscall.SIGKILL {
				w.s.stopStuckCheck()
				w.clk.Advance(5 * time.Minute)
			}
			w.sent = nil
			was, looks := w.logged.String(), 0
			stuckRelook = func() { looks++; change(w) }
			w.s.stopStuckCheck()
			if looks != 1 || len(w.sent) != 0 || w.logged.String() != was || before == syscall.SIGTERM && w.s.check.stopped != nil {
				t.Errorf("a lock found %s at the second of %d looks before %s: sent %v\n%s", name, looks+1, before, w.sent, w.logged.String())
			}
		}
	}
	w := newStuckWorld(t, os.Getpid())
	w.clk.Advance(5 * time.Minute)
	w.s.stopStuckCheck()
	w.h.Since = w.h.Since.Add(time.Minute)
	writeCheckLock(t, w.s.o.Paths, holderLine(t, w.h))
	w.clk.Advance(5 * time.Minute)
	w.s.stopStuckCheck()
	if !slices.Equal(w.sent, []syscall.Signal{syscall.SIGTERM, syscall.SIGTERM}) || w.s.check.stopped.killed {
		t.Errorf("a call after one that was stopped was sent, with it, %v", w.sent)
	}
}
