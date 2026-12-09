package daemon

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// group lists the fake's processes in the group; group 666 cannot be read.
func (f fakeProcs) group(pgid int) ([]procFacts, error) {
	if pgid == 666 {
		return nil, errors.New("the table could not be read")
	}
	var members []procFacts
	for _, p := range f {
		if p.PGID == pgid {
			members = append(members, p)
		}
	}
	return members, nil
}

func (fakeProcs) args(int) ([]string, error) {
	return nil, errors.New("this table has no command lines")
}

// fakeSessions is a process table a test writes with the command lines of
// its processes; one with none cannot have it read.
type fakeSessions struct {
	fakeProcs
	argv map[int][]string
}

func (f fakeSessions) args(pid int) ([]string, error) {
	if argv, ok := f.argv[pid]; ok {
		return argv, nil
	}
	return nil, errors.New("invalid argument")
}

// Rule 2 of the reconcile, the dead runs: the process group a dead run's
// session.pgid names is the run's session, to be signalled, only when its
// live members are every one this user's and one of them carries
// --session-id and the run's ID in its command line, as two arguments or
// within one: the leader while it lives, a member it left otherwise. A
// member whose command line cannot be read fails the check, unless it has
// left the group since. A group with no live member is said as that.
func TestASessionGroupIsTheRunsOnlyByItsMembers(t *testing.T) {
	const runID = "33333333-4444-4555-8666-777777777777"
	me := os.Getuid()
	member := func(pid, pgid int, change func(*procFacts)) procFacts {
		p := procFacts{PID: pid, PPID: 1, PGID: pgid, RUID: me, EUID: me}
		if change != nil {
			change(&p)
		}
		return p
	}
	runtime := []string{"node", "/opt/srt/cli.js", "--settings", "x.json", "--", "claude", "-p", "--session-id", runID}
	shell := []string{"/bin/sh", "-c", "exec env A=1 sandbox-exec -p '(x)' /bin/zsh -c 'claude -p --session-id " + runID + " --verbose'"}
	other := []string{"node", "/opt/srt/cli.js", "--", "claude", "--session-id", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12"}
	zombie := func(p *procFacts) { p.Zombie = true }
	for _, c := range []struct {
		name  string
		pgid  int
		procs []procFacts
		argv  map[int][]string
		want  string
	}{
		{"the runtime leads, with the flag as two arguments", 100, []procFacts{member(100, 100, nil), member(101, 100, nil)}, map[int][]string{100: runtime, 101: shell}, ""},
		{"the flag joined to its value", 100, []procFacts{member(100, 100, nil)}, map[int][]string{100: {"claude", "--session-id=" + runID}}, ""},
		{"the leader gone, a shell left with the flag in its -c", 100, []procFacts{member(101, 100, nil), member(102, 100, nil)}, map[int][]string{101: shell, 102: {"sleep", "5"}}, ""},
		// Process 103 is listed by the group's read, and has ended when its
		// command line is asked for.
		{"a member that ended since it was listed", 100, []procFacts{member(100, 100, nil), member(103, 100, nil)}, map[int][]string{100: runtime}, ""},
		{"the leader without the flag", 100, []procFacts{member(100, 100, nil), member(101, 100, nil)}, map[int][]string{100: {"sleep", "300"}, 101: shell}, "the group's leader, process 100, does not carry"},
		{"another run's session", 100, []procFacts{member(100, 100, nil)}, map[int][]string{100: other}, "does not carry --session-id " + runID},
		{"no member with the flag", 100, []procFacts{member(101, 100, nil)}, map[int][]string{101: {"sleep", "300"}}, "no member of the group carries"},
		{"another user's member", 100, []procFacts{member(100, 100, nil), member(101, 100, func(p *procFacts) { p.EUID = me + 1 })}, map[int][]string{100: runtime, 101: shell}, "process 101 of the group is not this user's"},
		{"another user's leader", 100, []procFacts{member(100, 100, func(p *procFacts) { p.RUID = me + 1 })}, map[int][]string{100: runtime}, "process 100 of the group is not this user's"},
		{"a command line that cannot be read", 100, []procFacts{member(100, 100, nil), member(104, 100, nil)}, map[int][]string{100: runtime}, "the command line of process 104 of the group cannot be read"},
		{"zombies only", 100, []procFacts{member(100, 100, zombie)}, nil, groupEmpty},
		{"a group that is gone", 200, nil, nil, groupEmpty},
		{"the group of process 1", 1, []procFacts{member(1, 1, nil)}, map[int][]string{1: runtime}, "is no process group a session has"},
		{"no group", 0, nil, nil, "is no process group a session has"},
		{"a table that cannot be read", 666, nil, nil, "could not be read"},
	} {
		procs := fakeProcs{}
		for _, p := range c.procs {
			procs[p.PID] = p
		}
		s := &server{procs: endedSince{fakeSessions{fakeProcs: procs, argv: c.argv}}}
		why := s.sessionWhy(c.pgid, runID)
		if (c.want == "" && why != "") || !strings.Contains(why, c.want) {
			t.Errorf("%s: %q, want %q", c.name, why, c.want)
		}
	}
	if !namesRun([]string{"claude", "--session-id", runID}, runID) || namesRun([]string{"claude", "--session-id"}, runID) || namesRun([]string{runID, "--session-id"}, runID) {
		t.Error("namesRun reads the flag and its value in the wrong places")
	}
}

// endedSince is a table whose process 103 ends once its group was listed: a
// zombie when its facts are read again.
type endedSince struct{ fakeSessions }

func (e endedSince) facts(pid int) (procFacts, error) {
	f, err := e.fakeSessions.facts(pid)
	if pid == 103 {
		f.Zombie = true
	}
	return f, err
}

// renumbered is a process table of one process group, whose one member is
// first at the session check, the first look, and then from the next look
// on: with then another process under the same number, the group emptied
// between two looks and its number was taken. Every member carries argv.
type renumbered struct {
	mu          sync.Mutex
	looks       int
	first, then procFacts
	argv        []string
}

func (r *renumbered) member() procFacts {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.looks <= 1 {
		return r.first
	}
	return r.then
}

func (r *renumbered) facts(pid int) (procFacts, error) {
	if m := r.member(); m.PID == pid {
		return m, nil
	}
	return procFacts{}, errNoProcess
}

func (r *renumbered) group(pgid int) ([]procFacts, error) {
	r.mu.Lock()
	r.looks++
	r.mu.Unlock()
	if m := r.member(); m.PGID == pgid {
		return []procFacts{m}, nil
	}
	return nil, nil
}

func (r *renumbered) args(int) ([]string, error) { return r.argv, nil }

// standingGroup starts a process group of the test's own that the stop
// signal does not end, once it is set to, and reports its number and
// whether it has ended.
func standingGroup(t *testing.T) (int, func() bool) {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command("/bin/sh", "-c", `trap '' TERM; : > "$0"; while :; do sleep 0.1; done`, ready)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); <-done })
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Lstat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the process group did not start")
		}
	}
	return cmd.Process.Pid, func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
}

// Rule 2 and the adopted run: the kill of a session's process group goes to
// the group the check found, and to no other under its number. A dead run's
// session group checked, sent the stop signal, and still there after its grace
// is killed only while it holds a process the check found; one that emptied
// during the grace, its number then another process's, is not killed, and the
// log says so. An adopted run's session group, read from session.pgid at the
// kill, is killed with the run only when it is found the run's session then.
// Each table is the fake's, over real groups of the test's own, so a kill is
// seen; the controls are the same groups kept.
func TestTheKillAfterTheGraceReidentifiesTheGroup(t *testing.T) {
	const runID = "33333333-4444-4555-8666-777777777777"
	was := sessionGrace
	sessionGrace = 300 * time.Millisecond
	t.Cleanup(func() { sessionGrace = was })
	me := os.Getuid()
	flagged := []string{"node", "/opt/srt/cli.js", "--", "claude", "--session-id", runID}
	member := func(pid int, started time.Time) procFacts {
		return procFacts{PID: pid, PPID: 1, PGID: pid, RUID: me, EUID: me, Started: started}
	}
	start := time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)
	writeGroupFile := func(p config.Paths, pgid int) {
		if err := os.MkdirAll(p.Run(runID), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p.Run(runID), runner.GroupFile), []byte(strconv.Itoa(pgid)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, taken := range []bool{true, false} {
		pgid, ended := standingGroup(t)
		then := member(pgid, start)
		if taken {
			then.Started = start.Add(time.Second)
		}
		logged := &lockedLog{}
		p := config.Paths{Root: t.TempDir()}
		s := &server{o: Options{Paths: p}, log: slog.New(slog.NewTextHandler(logged, nil)), procs: &renumbered{first: member(pgid, start), then: then, argv: flagged}}
		writeGroupFile(p, pgid)
		s.stopSession(runID)
		log := logged.String()
		if taken {
			time.Sleep(200 * time.Millisecond)
			if ended() || !strings.Contains(log, "holds none of the processes its check found") || strings.Contains(log, "it is killed") {
				t.Errorf("a group whose number another process took during the grace: ended %v\n%s", ended(), log)
			}
			continue
		}
		for deadline := time.Now().Add(10 * time.Second); !ended(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the control, the group the check found, was not killed\n%s", log)
			}
		}
	}

	for _, theirs := range []bool{true, false} {
		run, runEnded := standingGroup(t)
		session, sessionEnded := standingGroup(t)
		argv := flagged
		if theirs {
			argv = []string{"sleep", "300"}
		}
		logged := &lockedLog{}
		p := config.Paths{Root: t.TempDir()}
		s := &server{o: Options{Paths: p}, log: slog.New(slog.NewTextHandler(logged, nil)), procs: fakeSessions{fakeProcs: fakeProcs{session: member(session, start)}, argv: map[int][]string{session: argv}}}
		writeGroupFile(p, session)
		cs := NewChildren()
		cs.runDir = p.Run
		c := &child{Ticket: "sv-1", Builder: "b", PID: run, adopted: &adoption{same: func() bool { return true }, session: s.adoptedSession("sv-1", runID)}, runID: runID, ended: make(chan struct{})}
		cs.add(c)
		if !cs.kill(c, nil) {
			t.Fatal("the adopted run was not killed")
		}
		for deadline := time.Now().Add(10 * time.Second); !runEnded(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the adopted run's own group was not killed")
			}
		}
		if theirs {
			time.Sleep(200 * time.Millisecond)
			if sessionEnded() || !strings.Contains(logged.String(), "is not killed with it, since it is not found to be the run's session") {
				t.Errorf("a session group whose number is another's now: ended %v\n%s", sessionEnded(), logged.String())
			}
			continue
		}
		for deadline := time.Now().Add(10 * time.Second); !sessionEnded(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the control, the run's session group, was not killed\n%s", logged.String())
			}
		}
	}
}

// deadRun is a run ID of the dead runs' tests, the nth.
func deadRun(n int) string { return fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f%02d", n) }

// leftDead files a ticket of builder in svc and writes what a run of it on
// machine left when its process died: its claim and its move to in_progress,
// written as the run, which started at started and is bound to ten minutes;
// and, for a run of host-a, this machine's copy of its record. It holds no
// lock.
func leftDead(t *testing.T, p config.Paths, svc *ticket.Service, builder, runID, machine string, started time.Time) (*ticket.Ticket, *ticket.RunRecord) {
	t.Helper()
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: builder, Title: "left going by its run"})
	if err != nil {
		t.Fatal(err)
	}
	limits := config.Limits{Timeout: config.Duration(time.Minute), CheckTimeout: config.Duration(time.Minute), RunTimeout: config.Duration(10 * time.Minute)}.WithDefaults()
	rec := &ticket.RunRecord{
		RunID: runID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, Unattended: true, Machine: machine, StartedAt: started, Limits: &limits,
		BuilderPart: ticket.BuilderPart{Builder: builder, Gate: []ticket.GateResult{}},
	}
	own := svc.As(config.ActorSaasy, runID)
	for _, step := range [][2]string{{ticket.StatusReady, ticket.StatusClaimed}, {ticket.StatusClaimed, ticket.StatusInProgress}} {
		if _, err := own.Transition(t.Context(), tk.ID, []string{step[0]}, step[1], "", rec); err != nil {
			t.Fatal(err)
		}
	}
	if machine == "host-a" {
		keepRecord(t, p, rec)
	}
	return tk, rec
}

// keptAs writes rec, changed by change, as this machine's copy of its run's
// record in place of the one its run kept.
func keptAs(t *testing.T, p config.Paths, rec *ticket.RunRecord, change func(*ticket.RunRecord)) {
	t.Helper()
	kept := *rec
	change(&kept)
	keepRecord(t, p, &kept)
}

// inConflict keeps a remote copy beside the ticket's file, as a pull that
// conflicted leaves one; the records' next pull marks it in the index.
func inConflict(t *testing.T, svc *ticket.Service, id string) {
	t.Helper()
	raw, err := os.ReadFile(svc.Store.TicketPath(id))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Store.KeepConflict(id, raw); err != nil {
		t.Fatal(err)
	}
}

// refuseDeadFailure stands in for the write of a dead run's failure with one
// the records refuse for run failing, and the write itself for every other.
func refuseDeadFailure(t *testing.T, failing string) {
	t.Helper()
	was := writeDeadFailure
	writeDeadFailure = func(ctx context.Context, svc *ticket.Service, rec *ticket.RunRecord, reason string, at time.Time) (*ticket.Ticket, *ticket.RunRecord, error) {
		if rec.RunID == failing {
			return nil, nil, errors.New("the records refused the write")
		}
		return was(ctx, svc, rec, reason, at)
	}
	t.Cleanup(func() { writeDeadFailure = was })
}

// plantGroup writes pgid as the session's process group of the run, in its
// directory under p, as the launcher writes it.
func plantGroup(t *testing.T, p config.Paths, runID string, pgid int) {
	t.Helper()
	if err := os.MkdirAll(p.Run(runID), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Run(runID), runner.GroupFile), []byte(strconv.Itoa(pgid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// countLines counts the lines of the log that hold every one of parts.
func countLines(log string, parts ...string) int {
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

// leftCase is a ticket a dead runs' rule leaves where its run left it, and
// what is said of it: every one of says on one line, said once; nothing at all
// where says is empty.
type leftCase struct {
	name string
	tk   *ticket.Ticket
	says []string
}

// versionsOf reads the version of each case's ticket.
func versionsOf(t *testing.T, svc *ticket.Service, cases []leftCase) map[string]int {
	t.Helper()
	versions := map[string]int{}
	for _, c := range cases {
		got, err := svc.Store.ReadTicket(c.tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		versions[c.tk.ID] = got.Version
	}
	return versions
}

// checkLeft holds each case's ticket in_progress at the version it had, and
// what was said of it to the case's says.
func checkLeft(t *testing.T, svc *ticket.Service, log string, cases []leftCase, versions map[string]int) {
	t.Helper()
	for _, c := range cases {
		if got, err := svc.Store.ReadTicket(c.tk.ID); err != nil || got.Status != ticket.StatusInProgress || got.Version != versions[c.tk.ID] {
			t.Errorf("%s: the ticket was written: %+v, %v", c.name, got, err)
		}
		n := countLines(log, "ticket="+c.tk.ID)
		switch {
		case len(c.says) == 0 && n != 0:
			t.Errorf("%s: said %d times, want never\n%s", c.name, n, log)
		case len(c.says) > 0 && (n != 1 || countLines(log, append([]string{"ticket=" + c.tk.ID}, c.says...)...) != 1):
			t.Errorf("%s: said %d times, want once with %q\n%s", c.name, n, c.says, log)
		}
	}
}

// Rule 2 leaves a dead run's ticket where its run left it, and says so once
// however often the rule looks at it, where it cannot fail it: this machine's
// copy of the run's record missing, or naming another ticket or another
// Builder; a copy holding the URL of the pull request the run opened; and a
// failure the records refuse. A ticket in conflict is no run's: it is neither
// failed nor said, and its session's group file is not looked at. The control,
// a dead run with nothing in its way, is failed.
func TestRuleTwoLeavesWhatItCannotFailAndSaysItOnce(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c"}
	s, clk, logged := daemonOver(t, p, svc)
	now := clk.Now()
	missing, _ := leftDead(t, p, svc, "b", deadRun(1), "host-a", now)
	if err := os.RemoveAll(p.Run(deadRun(1))); err != nil {
		t.Fatal(err)
	}
	otherTicket, rec := leftDead(t, p, svc, "b", deadRun(2), "host-a", now)
	keptAs(t, p, rec, func(r *ticket.RunRecord) { r.Ticket = missing.ID })
	otherBuilder, rec := leftDead(t, p, svc, "b", deadRun(3), "host-a", now)
	keptAs(t, p, rec, func(r *ticket.RunRecord) { r.Builder = "c" })
	opened, rec := leftDead(t, p, svc, "b", deadRun(4), "host-a", now)
	keptAs(t, p, rec, func(r *ticket.RunRecord) { r.PRURL = "https://example.invalid/pr/9" })
	refused, _ := leftDead(t, p, svc, "b", deadRun(5), "host-a", now)
	refuseDeadFailure(t, deadRun(5))
	conflict, _ := leftDead(t, p, svc, "b", deadRun(6), "host-a", now)
	inConflict(t, svc, conflict.ID)
	plantGroup(t, p, deadRun(6), 1)
	control, _ := leftDead(t, p, svc, "b", deadRun(7), "host-a", now)
	const chief, unrecorded = "a dead run's ticket is left for the Chief", "a dead run's failure is not recorded"
	cases := []leftCase{
		{"a copy missing", missing, []string{chief, "record.json"}},
		{"a copy of another ticket's run", otherTicket, []string{chief, "it is the record of a run of ticket " + missing.ID + " by b"}},
		{"a copy of another Builder's run", otherBuilder, []string{chief, "it is the record of a run of ticket " + otherBuilder.ID + " by c"}},
		{"a copy with its pull request", opened, []string{unrecorded, "opened its pull request, https://example.invalid/pr/9"}},
		{"a failure the records refuse", refused, []string{unrecorded, "the records refused the write"}},
		{"a ticket in conflict", conflict, nil},
	}
	versions := versionsOf(t, svc, cases)

	for range 2 {
		s.failDeadRuns(t.Context())
	}
	checkLeft(t, svc, logged.String(), cases, versions)
	if _, err := os.Lstat(filepath.Join(p.Run(deadRun(6)), runner.GroupFile)); err != nil {
		t.Errorf("the session's group file of the ticket in conflict was looked at: %v", err)
	}
	if got, err := svc.Store.ReadTicket(control.ID); err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Errorf("the control: %+v, %v\n%s", got, err, logged.String())
	}
}

// Rule 3 leaves a ticket whose run started more than its bound and thirty
// minutes ago where its run left it, and says so once over the ticks that find
// it so, where it cannot fail it: a run of this machine's whose run lock is
// held here, a latest record with no start, this machine's copy of the record
// missing or another run's, and a failure the records refuse. A ticket in
// conflict is no run's: it is neither failed nor said. The control, past its
// bound with nothing in its way, is failed.
func TestRuleThreeLeavesWhatItCannotFailAndSaysItOnce(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c"}
	s, clk, logged := daemonOver(t, p, svc)
	past := clk.Now().Add(-(10*time.Minute + 30*time.Minute + time.Second))
	held, _ := leftDead(t, p, svc, "c", deadRun(11), "host-a", past)
	takeRunLock(t, p, "c", run.LockLine(deadRun(11), os.Getpid(), past))
	unstarted, _ := leftDead(t, p, svc, "b", deadRun(12), "host-b", time.Time{})
	missing, _ := leftDead(t, p, svc, "b", deadRun(13), "host-a", past)
	if err := os.RemoveAll(p.Run(deadRun(13))); err != nil {
		t.Fatal(err)
	}
	otherTicket, rec := leftDead(t, p, svc, "b", deadRun(14), "host-a", past)
	keptAs(t, p, rec, func(r *ticket.RunRecord) { r.Ticket = missing.ID })
	otherBuilder, rec := leftDead(t, p, svc, "b", deadRun(15), "host-a", past)
	keptAs(t, p, rec, func(r *ticket.RunRecord) { r.Builder = "c" })
	refused, _ := leftDead(t, p, svc, "b", deadRun(16), "host-b", past)
	refuseDeadFailure(t, deadRun(16))
	conflict, _ := leftDead(t, p, svc, "b", deadRun(17), "host-b", past)
	inConflict(t, svc, conflict.ID)
	control, _ := leftDead(t, p, svc, "b", deadRun(18), "host-b", past)
	if err := svc.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	const notFailed = "a run of this machine's past its bound is not failed"
	cases := []leftCase{
		{"a run whose lock is held here", held, []string{"a run past its bound still holds its run lock here; it is left alone", "run=" + deadRun(11)}},
		{"a latest record with no start", unstarted, []string{"has a run record with no started_at; it is left alone", "run=" + deadRun(12)}},
		{"a copy missing", missing, []string{notFailed, "record.json"}},
		{"a copy of another ticket's run", otherTicket, []string{notFailed, "it is the record of a run of ticket " + missing.ID + " by b"}},
		{"a copy of another Builder's run", otherBuilder, []string{notFailed, "it is the record of a run of ticket " + otherBuilder.ID + " by c"}},
		{"a failure the records refuse", refused, []string{"a dead run's failure is not recorded", "the records refused the write"}},
		{"a ticket in conflict", conflict, nil},
	}
	versions := versionsOf(t, svc, cases)

	for range 3 {
		s.failOverdue()
	}
	checkLeft(t, svc, logged.String(), cases, versions)
	if got, err := svc.Store.ReadTicket(control.ID); err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Errorf("the control: %+v, %v\n%s", got, err, logged.String())
	}
}

// A dead run whose record names this machine, and whose copy its run kept
// under another config root, so that it is missing here, is left for the
// Chief: said once at rule 2, and once at rule 3 once the run is past its
// bound and thirty minutes, however often either looks at it.
func TestADeadRunWhoseCopyIsUnderAnotherRootIsLeftForTheChief(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	tk, rec := leftDead(t, p, svc, "b", deadRun(21), "host-a", clk.Now())
	keepRecord(t, config.Paths{Root: t.TempDir()}, rec)
	if err := os.RemoveAll(p.Run(deadRun(21))); err != nil {
		t.Fatal(err)
	}
	before, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s.failDeadRuns(t.Context())
	}
	clk.Advance(10*time.Minute + 30*time.Minute + time.Second)
	for range 2 {
		s.failOverdue()
	}
	log := logged.String()
	if countLines(log, "ticket="+tk.ID) != 2 || countLines(log, "ticket="+tk.ID, "a dead run's ticket is left for the Chief", "record.json") != 1 ||
		countLines(log, "ticket="+tk.ID, "a run of this machine's past its bound is not failed", "record.json") != 1 {
		t.Errorf("the run was not said once at each rule:\n%s", log)
	}
	if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Status != ticket.StatusInProgress || got.Version != before.Version {
		t.Errorf("the ticket was written: %+v, %v", got, err)
	}
}

// Rule 3 runs after the tick's pull, and not at a tick whose pull fails (the
// records lock a folder, which the pull cannot take): a ticket whose run is
// past its bound and thirty minutes is then neither failed nor said, and is
// failed at the next tick, whose pull goes through.
func TestRuleThreeIsSkippedAtATickWhosePullFails(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	tk, _ := leftDead(t, p, svc, "b", deadRun(31), "host-b", clk.Now().Add(-(10*time.Minute + 30*time.Minute + time.Second)))
	before, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	lock := svc.Store.Dir + ".lock"
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lock, 0o755); err != nil {
		t.Fatal(err)
	}
	s.dispatch(t.Context())
	log := logged.String()
	if !strings.Contains(log, "the records could not be brought up to date") || strings.Contains(log, "ticket="+tk.ID) {
		t.Errorf("the tick whose pull failed:\n%s", log)
	}
	if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Status != ticket.StatusInProgress || got.Version != before.Version {
		t.Errorf("the ticket at the tick whose pull failed: %+v, %v", got, err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	s.dispatch(t.Context())
	if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Status != ticket.StatusReady || countLines(logged.String(), "a dead run's ticket is failed", "ticket="+tk.ID) != 1 {
		t.Errorf("the ticket at the tick whose pull went through: %+v, %v\n%s", got, err, logged.String())
	}
}

// A child that ends without recording its end, whose ticket was returned by
// hand and taken up by another run since, its latest run now that run's at
// the same status, is said taken up by another run, and nothing is written:
// the ticket, and the child's run's record, stay as they were.
func TestAChildsEndWhoseTicketAnotherRunTookUpWritesNothing(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	tk, _ := leftDead(t, p, svc, "b", deadRun(41), "host-a", clk.Now())
	if _, err := svc.SetStatus(t.Context(), tk.ID, ticket.StatusReady); err != nil {
		t.Fatal(err)
	}
	limits := config.Limits{RunTimeout: config.Duration(10 * time.Minute)}.WithDefaults()
	next := &ticket.RunRecord{
		RunID: deadRun(42), Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, Unattended: true, StartedAt: clk.Now().Add(time.Minute), Limits: &limits,
		BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}},
	}
	for _, step := range [][2]string{{ticket.StatusReady, ticket.StatusClaimed}, {ticket.StatusClaimed, ticket.StatusInProgress}} {
		if _, err := svc.As(config.ActorSaasy, next.RunID).Transition(t.Context(), tk.ID, []string{step[0]}, step[1], "", next); err != nil {
			t.Fatal(err)
		}
	}
	before, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	ran, err := os.ReadFile(svc.Store.RunPath(deadRun(41)))
	if err != nil {
		t.Fatal(err)
	}

	s.ended(&child{Ticket: tk.ID, Builder: "b", runID: deadRun(41)})
	if log := logged.String(); countLines(log, "its ticket was taken up by another run since; nothing is written", "run="+deadRun(41)) != 1 || strings.Contains(log, "a dead run") {
		t.Errorf("the child's end was said as:\n%s", log)
	}
	if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Status != ticket.StatusInProgress || got.Version != before.Version {
		t.Errorf("the ticket was written: %+v, %v", got, err)
	}
	if now, err := os.ReadFile(svc.Store.RunPath(deadRun(41))); err != nil || string(now) != string(ran) {
		t.Errorf("the child's run's record was written: %v", err)
	}
}

// A child that ends without recording its end while the daemon stops leaves
// its ticket where its run left it, for the next start to fail as a dead run,
// said so, and no failure is written. The control: the same end while the
// daemon is not stopping is a dead run's, and its ticket is failed.
func TestAChildsEndWhileTheDaemonStopsLeavesItsTicket(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	tk, _ := leftDead(t, p, svc, "b", deadRun(51), "host-a", clk.Now())
	before, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.stopping.Store(true)
	s.ended(&child{Ticket: tk.ID, Builder: "b", runID: deadRun(51)})
	if log := logged.String(); countLines(log, "while the daemon stops; its ticket is left where the run left it", "run="+deadRun(51)) != 1 || strings.Contains(log, "is failed") {
		t.Errorf("the child's end while the daemon stops was said as:\n%s", log)
	}
	got, err := svc.Store.ReadTicket(tk.ID)
	if err != nil || got.Status != ticket.StatusInProgress || got.Version != before.Version {
		t.Errorf("the ticket was written: %+v, %v", got, err)
	}
	if ran, err := svc.Store.ReadRun(deadRun(51)); err != nil || ran.Failure != nil || ran.EndedAt != nil {
		t.Errorf("a failure was written for the run: %+v, %v", ran, err)
	}

	s.stopping.Store(false)
	s.ended(&child{Ticket: tk.ID, Builder: "b", runID: deadRun(51)})
	if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Errorf("the control, the same end with the daemon not stopping: %+v, %v\n%s", got, err, logged.String())
	}
}

// The session's stop grace, between the stop signal to a session's process
// group and its kill, starts at twenty seconds.
func TestTheSessionsGraceStartsAtTwentySeconds(t *testing.T) {
	if sessionGrace != 20*time.Second {
		t.Errorf("the session's grace starts at %s, want twenty seconds", sessionGrace)
	}
}

// joined is a process table of one process group, led by leader, which
// carries argv: from the second look at the group on, after the session's
// check, a process of another user is in it too.
type joined struct {
	mu     sync.Mutex
	looks  int
	leader procFacts
	argv   []string
	// joins is unset in the control, whose group no one joins.
	joins bool
}

func (j *joined) facts(pid int) (procFacts, error) {
	if pid == j.leader.PID {
		return j.leader, nil
	}
	return procFacts{}, errNoProcess
}

func (j *joined) group(pgid int) ([]procFacts, error) {
	j.mu.Lock()
	j.looks++
	looks := j.looks
	j.mu.Unlock()
	if pgid != j.leader.PGID {
		return nil, nil
	}
	members := []procFacts{j.leader}
	if j.joins && looks > 1 {
		members = append(members, procFacts{PID: j.leader.PID + 1, PPID: 1, PGID: pgid, RUID: os.Getuid() + 1, EUID: os.Getuid() + 1})
	}
	return members, nil
}

func (j *joined) args(int) ([]string, error) { return j.argv, nil }

// A session's process group that holds another user's process after its
// grace is not killed, though the check found it the run's session before the
// stop signal and its leader is still in it. The control, the same group with
// no one joining it, is killed after the grace.
func TestAnotherUsersMemberAfterTheGraceKeepsTheGroupFromTheKill(t *testing.T) {
	const runID = "33333333-4444-4555-8666-777777777777"
	was := sessionGrace
	sessionGrace = 300 * time.Millisecond
	t.Cleanup(func() { sessionGrace = was })
	for _, joins := range []bool{true, false} {
		pgid, ended := standingGroup(t)
		me := os.Getuid()
		logged := &lockedLog{}
		p := config.Paths{Root: t.TempDir()}
		table := &joined{leader: procFacts{PID: pgid, PPID: 1, PGID: pgid, RUID: me, EUID: me, Started: time.Now()}, argv: []string{"node", "/opt/srt/cli.js", "--", "claude", "--session-id", runID}, joins: joins}
		s := &server{o: Options{Paths: p}, log: slog.New(slog.NewTextHandler(logged, nil)), procs: table}
		plantGroup(t, p, runID, pgid)
		s.stopSession(runID)
		if joins {
			time.Sleep(200 * time.Millisecond)
			if log := logged.String(); ended() || !strings.Contains(log, "holds another user's process after its grace; it is not killed") || strings.Contains(log, "it is killed") {
				t.Errorf("a group another user's process joined during the grace: ended %v\n%s", ended(), log)
			}
			continue
		}
		for deadline := time.Now().Add(10 * time.Second); !ended(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the control, a group no one joined, was not killed\n%s", logged.String())
			}
		}
	}
}

// The kill of a session's process group comes at the end of its grace: with
// the grace shortened to two seconds, the stop of the session, from its start
// to its return once the group is killed, takes two seconds or more and less
// than four, and the group, which the stop signal does not end, is gone.
func TestASessionsGroupIsKilledAtTheEndOfItsGrace(t *testing.T) {
	const runID = "33333333-4444-4555-8666-777777777777"
	const grace = 2 * time.Second
	was := sessionGrace
	sessionGrace = grace
	t.Cleanup(func() { sessionGrace = was })
	pgid, ended := standingGroup(t)
	me := os.Getuid()
	logged := &lockedLog{}
	p := config.Paths{Root: t.TempDir()}
	table := &joined{leader: procFacts{PID: pgid, PPID: 1, PGID: pgid, RUID: me, EUID: me, Started: time.Now()}, argv: []string{"node", "/opt/srt/cli.js", "--", "claude", "--session-id", runID}}
	s := &server{o: Options{Paths: p}, log: slog.New(slog.NewTextHandler(logged, nil)), procs: table}
	plantGroup(t, p, runID, pgid)
	start := time.Now()
	s.stopSession(runID)
	took := time.Since(start)
	for deadline := time.Now().Add(10 * time.Second); !ended(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the group was not killed after its grace\n%s", logged.String())
		}
	}
	if took < grace || took >= 2*grace {
		t.Errorf("the group was killed %s after its stop began, want two seconds or more and less than four\n%s", took, logged.String())
	}
}
