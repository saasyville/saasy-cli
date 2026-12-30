package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The queue's order, over records with no git: the candidates take a task at
// changes_requested as they take one at ready, its dependencies done; one that
// holds a repo Builder lane comes before an older, urgent one at ready,
// whichever Builder each is for, and one that holds none after them, by its own
// urgency, priority, and age.
func TestALanesHolderComesBeforeEveryTicketThatHoldsNone(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c"}
	s, _, _ := daemonOver(t, p, svc)
	create := func(builder, title string, urgent bool, status string, deps ...string) *ticket.Ticket {
		t.Helper()
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: builder, Title: title, Urgent: urgent, DependsOn: deps})
		if err == nil && status != ticket.StatusReady {
			tk, err = svc.SetStatus(t.Context(), tk.ID, status)
		}
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	older := create("b", "an older, urgent ready task", true, ticket.StatusReady)
	other := create("c", "another builder's urgent ready task", true, ticket.StatusReady)
	undone := create("c", "not done", false, ticket.StatusBacklog)
	create("b", "a round whose dependency is not done", true, ticket.StatusChangesRequested, undone.ID)
	round := create("b", "a round", false, ticket.StatusChangesRequested)
	order := func() []string {
		t.Helper()
		tasks, _, err := s.candidates()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, t := range tasks {
			out = append(out, t.ID)
		}
		return out
	}
	if got, want := order(), []string{older.ID, other.ID, round.ID}; !slices.Equal(got, want) {
		t.Errorf("the candidates, none holding a lane: %v, want %v", got, want)
	}
	holdsLane(t, svc, round.ID)
	if got, want := order(), []string{round.ID, older.ID, other.ID}; !slices.Equal(got, want) {
		t.Errorf("the candidates, the round holding a lane: %v, want %v", got, want)
	}
}

// holdsLane has ticket id hold a repo Builder lane, as its claim does.
func holdsLane(t *testing.T, svc *ticket.Service, id string) {
	t.Helper()
	if _, err := svc.Update(t.Context(), id, "lane", func(x *ticket.Ticket) error { x.HoldsLane = true; return nil }); err != nil {
		t.Fatal(err)
	}
}

// standIn makes the daemon's program a stand-in for `saasy run` that writes,
// under record, the folder it works in (dir-<ticket>) and what its standard
// input held (stdin-<ticket>), then its arguments (args-<ticket>), moved
// there whole, since a test takes that file as the sign the child started
// and reads it then; and waits for record/end-<ticket>; the children it is
// started as are ended as the test ends.
func standIn(t *testing.T, s *server) (record string) {
	t.Helper()
	record = t.TempDir()
	script := `#!/bin/sh
rec='` + record + `'
pwd -P > "$rec/dir-$2"
cat > "$rec/stdin-$2"
printf '%s\n' "$@" > "$rec/args-$2.part"
mv "$rec/args-$2.part" "$rec/args-$2"
while [ ! -f "$rec/end-$2" ]; do sleep 0.05; done
`
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "saasy")
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if s.program, err = rememberProgram(program); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, c := range s.children.all() {
			_ = os.WriteFile(filepath.Join(record, "end-"+c.Ticket), nil, 0o644)
		}
		for deadline := time.Now().Add(20 * time.Second); s.children.Count() > 0 && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
		}
	})
	return record
}

// argsOf is what the stand-in of the ticket id said it was started with, ""
// before it has.
func argsOf(record, id string) string {
	raw, _ := os.ReadFile(filepath.Join(record, "args-"+id))
	return string(raw)
}

// failedAt files a task of builder's and fails its run at its pull request,
// with its commit verified, as a run owed a gate-again leaves it.
func failedAt(t *testing.T, p config.Paths, svc *ticket.Service, builder, title, runID string) *ticket.Ticket {
	t.Helper()
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: builder, Title: title})
	if err != nil {
		t.Fatal(err)
	}
	failAt(t, p, svc, tk, runID, run.StagePR, true)
	if tk, err = svc.Store.ReadTicket(tk.ID); err != nil {
		t.Fatal(err)
	}
	return tk
}

// A pull that fails is said once over the ticks that fail the same way, and
// nothing after the pull runs: rule 3 looks at no ticket past its bound, the
// poll reads no config, and nothing is picked. The control: once the pull
// goes through, the same tick does each.
func TestAFailedPullIsSaidOnceAndNothingAfterItRuns(t *testing.T) {
	ctx := t.Context()
	p, svc := recordsWithoutGit(t)
	overdue, _ := hungRun(t, p, svc)
	s, clk, logged := daemonOver(t, p, svc)
	s.cap = 2
	if _, err := svc.Create(ctx, ticket.Ticket{To: "b", Title: "to pick"}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(72 * time.Hour)
	// A link in place of the records lock, which its open refuses.
	lock := svc.Store.Dir + ".lock"
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), lock); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		s.dispatch(ctx)
	}
	log := logged.String()
	if n := strings.Count(log, "the records could not be brought up to date; nothing is dispatched until they are"); n != 1 {
		t.Errorf("the failed pull was said %d times:\n%s", n, log)
	}
	ruleThree, polled := strings.Contains(log, "ticket="+overdue.ID), strings.Contains(log, "the machine's config could not be read")
	if ruleThree || polled || s.charterSaid != "" || s.children.Count() != 0 {
		t.Errorf("a tick went on past its failed pull: rule 3 %v, the poll %v, the pick %q\n%s", ruleThree, polled, s.charterSaid, log)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	s.dispatch(ctx)
	log = logged.String()
	ruleThree, polled = strings.Contains(log, "ticket="+overdue.ID), strings.Contains(log, "the machine's config could not be read")
	if !ruleThree || !polled || s.charterSaid == "" {
		t.Errorf("the control, a tick whose pull went through: rule 3 %v, the poll %v, the pick %q\n%s", ruleThree, polled, s.charterSaid, log)
	}
}

// goingChild starts a child of ticket id, from a program of its own, that goes
// until the func returned ends it and waits for its end, which nothing
// judges.
func goingChild(t *testing.T, s *server, id, builder string) (end func()) {
	t.Helper()
	record := t.TempDir()
	program := filepath.Join(t.TempDir(), "going")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nwhile [ ! -f '"+record+"/end' ]; do sleep 0.05; done\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	place := takePlaceOf(t, s.o.Paths, os.Getpid())
	c := &child{Ticket: id, Builder: builder, Started: s.now(), Bound: time.Hour, place: place.File()}
	if err := s.children.launch(program, c, nil, nil, nil, t.TempDir(), s.log, func(*child) {}); err != nil {
		t.Fatal(err)
	}
	place.Close()
	t.Cleanup(func() { _ = syscall.Kill(-c.PID, syscall.SIGKILL) })
	return func() {
		t.Helper()
		if err := os.WriteFile(filepath.Join(record, "end"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		select {
		case <-c.ended:
		case <-time.After(20 * time.Second):
			t.Fatal("the going child did not end")
		}
	}
}

// The charter is read only with something to start and room for it, under the
// program file as it was read: not while the cap is full, nor while the
// program file is stale, a ready ticket waiting all the same; and it is read
// for a gate-again owed alone. Over records with no git, a read of the charter
// is said as its hold (charterSaid).
func TestTheCharterIsReadOnlyWithRoomAndTheProgramAsItWasRead(t *testing.T) {
	ctx := t.Context()
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c"}
	s, clk, logged := daemonOver(t, p, svc)
	s.lease = newLease(newFakeStore(), "host-a", clk)
	s.lease.Log = s.log
	if err := s.lease.Take(ctx, false); err != nil {
		t.Fatal(err)
	}
	ready, err := svc.Create(ctx, ticket.Ticket{To: "b", Title: "waits"})
	if err != nil {
		t.Fatal(err)
	}
	end := goingChild(t, s, "ex-0000001", "c")
	read := func(what string, want bool) {
		t.Helper()
		s.charterSaid = ""
		if err := s.tick(ctx); err != nil {
			t.Fatal(err)
		}
		if got := s.charterSaid != ""; got != want {
			t.Errorf("%s: the charter read %v, want %v\n%s", what, got, want, logged.String())
		}
	}
	s.cap = 1
	read("the cap full", false)
	s.cap = 2
	was, err := os.ReadFile(s.program.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.program.Path, append(was, " changed"...), 0o755); err != nil {
		t.Fatal(err)
	}
	read("the program file stale", false)
	if err := os.WriteFile(s.program.Path, was, 0o755); err != nil {
		t.Fatal(err)
	}
	read("room, and the program as it was read", true)
	if got, err := svc.Store.ReadTicket(ready.ID); err != nil || got.Status != ticket.StatusReady {
		t.Errorf("the ticket that waited: %+v, %v", got, err)
	}
	if _, err := svc.SetStatus(ctx, ready.ID, ticket.StatusBacklog); err != nil {
		t.Fatal(err)
	}
	read("nothing to start", false)
	s.owe(failedAt(t, p, svc, "b", "owed a gate-again", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f16").ID)
	read("a gate-again owed alone", true)
	end()
}

// With two gate-agains owed and room for one, the one of the lower ticket ID
// starts, and the other stays owed.
func TestTheLowerOfTwoOwedGateAgainsStartsFirst(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c"}
	s, _, logged := daemonOver(t, p, svc)
	s.cap = 1
	record := standIn(t, s)
	b, c := claudeMachine(t, s), claudeMachine(t, s)
	b.Remote, c.Remote = "git@example.invalid:o/b.git", "git@example.invalid:o/c.git"
	ch := &charter.Charter{Project: "p", Builders: config.Builders{"b": b, "c": c}}
	one := failedAt(t, p, svc, "b", "owed one", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f17")
	two := failedAt(t, p, svc, "c", "owed two", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f18")
	lower, higher := one.ID, two.ID
	if higher < lower {
		lower, higher = higher, lower
	}
	s.owe(higher)
	s.owe(lower)
	s.startOwed(t.Context(), ch, s.owedNow())
	if !s.children.Running(lower) || s.children.Running(higher) {
		t.Fatalf("with room for one: %s started %v, %s started %v\n%s", lower, s.children.Running(lower), higher, s.children.Running(higher), logged.String())
	}
	await(t, logged, "the gate-again's arguments", func() bool { return argsOf(record, lower) != "" })
	if !strings.Contains(argsOf(record, lower), "\n--gate-again\n") {
		t.Errorf("the run started: %q", argsOf(record, lower))
	}
	if owed := s.owedTickets(); !slices.Equal(owed, []string{higher}) {
		t.Errorf("owed after the start: %v, want %s", owed, higher)
	}
}

// An owed gate-again starts though its ticket is held at its version: a hold
// keeps the pick off a ticket, not the gate-again it is owed.
func TestAnOwedGateAgainStartsThoughItsTicketIsHeld(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	s.cap = 2
	standIn(t, s)
	ch := &charter.Charter{Project: "p", Builders: config.Builders{"b": claudeMachine(t, s)}}
	tk := failedAt(t, p, svc, "b", "held and owed", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f19")
	s.owe(tk.ID)
	tk, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.hold(tk.ID, tk.Version)
	s.startOwed(t.Context(), ch, s.owedNow())
	if !s.children.Running(tk.ID) || len(s.owedTickets()) != 0 || !s.isHeld(tk.ID, tk.Version) {
		t.Errorf("a held ticket's gate-again: started %v, owed %v, held %v\n%s", s.children.Running(tk.ID), s.owedTickets(), s.isHeld(tk.ID, tk.Version), logged.String())
	}
}

// An owed gate-again is dropped, nothing started, when its ticket is no longer
// failed, or its Builder is not registered; and none starts of a ticket in
// conflict, which stays owed one until the conflict is resolved. The control:
// one owed that can run starts.
func TestAnOwedGateAgainIsDroppedWhereItsTicketNoLongerTakesOne(t *testing.T) {
	ctx := t.Context()
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "z"}
	s, _, logged := daemonOver(t, p, svc)
	s.cap = 2
	standIn(t, s)
	ch := &charter.Charter{Project: "p", Builders: config.Builders{"b": claudeMachine(t, s)}}
	returned := failedAt(t, p, svc, "b", "returned to ready", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f23")
	unregistered := failedAt(t, p, svc, "z", "of a builder the charter does not register", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f21")
	conflict := failedAt(t, p, svc, "b", "in conflict", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f20")
	for _, c := range []struct {
		name, id string
		then     func(id string) error
		owed     []string
	}{
		{"a ticket no longer failed", returned.ID, func(id string) error { _, err := svc.SetStatus(ctx, id, ticket.StatusReady); return err }, []string{}},
		{"a ticket whose builder is not registered", unregistered.ID, func(string) error { return nil }, []string{}},
		{"a ticket in conflict", conflict.ID, func(id string) error { return svc.Index.SetConflict(svc.Project, id, true) }, []string{conflict.ID}},
	} {
		s.owe(c.id)
		if err := c.then(c.id); err != nil {
			t.Fatal(err)
		}
		s.startOwed(t.Context(), ch, s.owedNow())
		if s.children.Count() != 0 || !slices.Equal(s.owedTickets(), c.owed) {
			t.Errorf("%s: %d children, owed %v\n%s", c.name, s.children.Count(), s.owedTickets(), logged.String())
		}
	}
	ok := failedAt(t, p, svc, "b", "owed, and can run", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f22")
	s.owe(ok.ID)
	s.startOwed(t.Context(), ch, s.owedNow())
	if !s.children.Running(ok.ID) {
		t.Errorf("the control: the gate-again owed did not start\n%s", logged.String())
	}
}

// A child works in the project's folder, and its standard input reads its end
// at once: nothing is handed it there.
func TestAChildWorksInTheProjectsFolderWithNothingOnItsInput(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	record := standIn(t, s)
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "where it works"})
	if err != nil {
		t.Fatal(err)
	}
	s.launch(tk, run.Secrets{}, time.Hour, false)
	await(t, logged, "the child to read its input to its end", func() bool { return argsOf(record, tk.ID) != "" })
	want, err := filepath.EvalSymlinks(p.Project("p"))
	if err != nil {
		t.Fatal(err)
	}
	if dir, _ := os.ReadFile(filepath.Join(record, "dir-"+tk.ID)); strings.TrimSpace(string(dir)) != want {
		t.Errorf("the child works in %q, want the project's folder %s", dir, want)
	}
	if in, err := os.ReadFile(filepath.Join(record, "stdin-"+tk.ID)); err != nil || len(in) != 0 {
		t.Errorf("the child's standard input held %q, %v", in, err)
	}
}

// A records read that fails at the pick is said once over the ticks that fail
// so, until its reason changes; nothing is picked meanwhile. The failed read
// hands back the index's own entries with its error, so a pick that went on
// past it would have a ticket to start, and would read the charter.
func TestARecordsReadThatFailsAtThePickIsSaidOnceUntilItsReasonChanges(t *testing.T) {
	ctx := t.Context()
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	s.cap = 2
	if _, err := svc.Create(ctx, ticket.Ticket{To: "b", Title: "to pick"}); err != nil {
		t.Fatal(err)
	}
	why := errors.New("the index is locked")
	was := listAtPick
	listAtPick = func(ix *ticket.Index, f ticket.Filter) ([]*ticket.Entry, error) {
		entries, err := was(ix, f)
		if err != nil || len(entries) != 1 {
			t.Errorf("the index's own read: %d entries, %v", len(entries), err)
		}
		return entries, why
	}
	t.Cleanup(func() { listAtPick = was })
	for range 3 {
		s.dispatch(ctx)
	}
	why = errors.New("the index is gone")
	for range 2 {
		s.dispatch(ctx)
	}
	log := logged.String()
	if strings.Count(log, "the records could not be read; nothing is dispatched until they can") != 2 || strings.Count(log, "the index is locked") != 1 || strings.Count(log, "the index is gone") != 1 {
		t.Errorf("the failed read, want it said once for each reason:\n%s", log)
	}
	if s.charterSaid != "" || s.children.Count() != 0 {
		t.Errorf("a pick went on with the records unread: charter %q, %d children", s.charterSaid, s.children.Count())
	}
}

// A Builder's pause flag that cannot be read, its folder at mode 000, takes
// the Builder for paused, and is warned at every ask.
func TestAnUnreadablePauseFlagIsWarnedAtEveryAsk(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a folder whatever its mode")
	}
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	paused := p.Paused("p")
	if err := os.MkdirAll(paused, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(paused, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(paused, 0o755) })
	for i := 0; i < 3; i++ {
		if !s.builderPaused("b") {
			t.Errorf("ask %d: a flag that cannot be read is not a pause", i)
		}
	}
	if n := strings.Count(logged.String(), `level=WARN msg="the pause flag could not be read; the builder is taken for paused" builder=b`); n != 3 {
		t.Errorf("the unreadable flag was warned %d times over three asks:\n%s", n, logged.String())
	}
}

// One take's reader of the Builders' thresholds reads the charter once,
// however many Builders it is asked for, and gives each its own, the default
// for a Builder the charter does not name; a read that fails is the ask's
// error, and the charter is read again at the next ask; and each take's
// reader reads the charter afresh, so a change the Chief makes reaches the
// next take.
func TestATakesThresholdsReadTheCharterOnce(t *testing.T) {
	builders := config.Builders{"b": {RoundsBeforeApproval: 3}}
	reads, fails := 0, true
	s := &server{charterOf: func(context.Context) (*charter.Charter, error) {
		reads++
		if fails {
			fails = false
			return nil, errors.New("origin did not answer")
		}
		return &charter.Charter{Builders: builders}, nil
	}}
	read := s.thresholds()
	if _, err := read(t.Context(), "b"); err == nil || err.Error() != "origin did not answer" {
		t.Errorf("a read of a charter that fails: %v", err)
	}
	for _, c := range []struct {
		builder string
		want    int
	}{{"b", 3}, {"c", config.DefaultRoundsBeforeApproval}, {"b", 3}} {
		if got, err := read(t.Context(), c.builder); err != nil || got != c.want {
			t.Errorf("%s's threshold: %d, %v; want %d", c.builder, got, err, c.want)
		}
	}
	if reads != 2 {
		t.Errorf("the charter was read %d times for one take; want the failed read and one more", reads)
	}
	builders = config.Builders{"b": {RoundsBeforeApproval: 1}}
	if got, err := s.thresholds()(t.Context(), "b"); err != nil || got != 1 || reads != 3 {
		t.Errorf("the next take's reader: %d, %v, after %d reads; want 1, read afresh", got, err, reads)
	}
}
