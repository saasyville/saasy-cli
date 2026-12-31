package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The queue of a repository: who starts, who waits for its lane, and that one
// that cannot start keeps no other waiting.

// A repository's second ticket, though urgent and another Builder's, waits while
// the first holds the lane, wherever that one stands and whether or not its own
// later run starts, with nothing said on it; and it starts at the first tick
// after the first is closed or parked and no run of it goes here, its lock not
// known counted as one that goes. Another repository's starts meanwhile.
func TestTheNextTicketWaitsUntilTheFirstIsClosedOrParked(t *testing.T) {
	for _, row := range []struct{ status, end string }{
		{ticket.StatusFailed, ticket.StatusBacklog}, {ticket.StatusBlocked, ticket.StatusBacklog}, {ticket.StatusInReview, ticket.StatusDone},
		{ticket.StatusChangesRequested, ticket.StatusDone}, {ticket.StatusReady, ticket.StatusBacklog},
	} {
		w := newWaitWorld(t)
		starts := w.refusing("busy")
		first := failedAt(t, w.s.o.Paths, w.svc, "b", "first", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f20")
		_, err := w.svc.Update(t.Context(), first.ID, row.status, func(x *ticket.Ticket) error { x.Status = row.status; return nil })
		must(t, err)
		second, elsewhere := w.file("c", "second", true), w.file("e", "another repository's", false)
		w.tick()
		_ = starts(elsewhere.ID) // the ends handled
		w.tick()
		again := map[string]int{ticket.StatusChangesRequested: 2, ticket.StatusReady: 2}[row.status]
		if a, b, c := starts(first.ID), starts(second.ID), starts(elsewhere.ID); a != again || b != 0 || c != 2 || len(w.said(second.ID)) != 0 || countLines(w.logged.String(), "no repo Builder lane is free on a repository", first.ID) != 1 {
			t.Errorf("the first %s: it started %d times, want %d; the second %d, another repository's %d, said %q\n%s", row.status, a, again, b, c, w.said(second.ID), w.logged.String())
		}
		lock := w.s.o.Paths.TicketLock("p", first.ID)
		going := takeLockAt(t, lock, "")
		_, err = w.svc.SetStatus(t.Context(), first.ID, row.end)
		must(t, err)
		w.tick()
		must(t, going.Close())
		mend := notKnown(t, lock)
		w.tick()
		if n := starts(second.ID); n != 0 {
			t.Errorf("the first %s from %s while its run may go: the second started %d times", row.end, row.status, n)
		}
		mend()
		w.tick()
		if n := starts(second.ID); n != 1 {
			t.Errorf("the first %s from %s: the second started %d times, want once\n%s", row.end, row.status, n, w.logged.String())
		}
	}
}

// One that cannot start, whatever stops it, holds up neither its repository's
// next ticket nor a later one of its own Builder's that can: a run by hand that
// has claimed nothing yet is such a one, and so is a lock that turns not known
// once the tick has read the queue.
func TestATicketThatCannotStartHoldsUpNoneBehindIt(t *testing.T) {
	hers := func(w *waitWorld) { // b on an account of its own
		b := w.ch.Builders["b"]
		b.Account = "own"
		w.ch.Builders["b"] = b
	}
	for name, row := range map[string]struct {
		stop func(w *waitWorld, first *ticket.Ticket)
		own  int // how often b's own next starts, which is the one started where it can
	}{
		"its Builder unregistered":     {func(w *waitWorld, _ *ticket.Ticket) { delete(w.ch.Builders, "b") }, 0},
		"its Builder paused":           {func(w *waitWorld, _ *ticket.Ticket) { must(t, run.SetPause(w.s.o.Paths, "p", run.Pause{Builder: "b"})) }, 0},
		"an older saasy's run":         {func(w *waitWorld, _ *ticket.Ticket) { takeLockAt(t, w.s.o.Paths.BuilderLock("p", "b"), "") }, 0},
		"its account not set up here":  {func(w *waitWorld, _ *ticket.Ticket) { hers(w) }, 0},
		"its wait after a refusal":     {func(w *waitWorld, first *ticket.Ticket) { w.s.refusedBefore(first.ID, first.Version) }, 1},
		"a run by hand before a claim": {func(w *waitWorld, first *ticket.Ticket) { takeLockAt(t, w.s.o.Paths.TicketLock("p", first.ID), "") }, 1},
		"its lock turned not known": {func(w *waitWorld, first *ticket.Ticket) {
			was := listAtPick
			listAtPick = func(ix *ticket.Index, f ticket.Filter) ([]*ticket.Entry, error) {
				listAtPick = was
				defer notKnown(t, w.s.o.Paths.TicketLock("p", first.ID))
				return was(ix, f)
			}
		}, 1},
	} {
		w := newWaitWorld(t)
		record := standIn(t, w.s)
		first, own, next := w.file("b", "first", true), w.file("b", "b's next", false), w.file("c", "c's", false)
		row.stop(w, first)
		w.tick()
		started := func(tk *ticket.Ticket) int {
			if w.s.children.Running(tk.ID) {
				return 1
			}
			return 0
		}
		if a, b, c := started(first), started(own), started(next); a != 0 || b != row.own || c != 1-row.own {
			t.Errorf("%s: the first started %d times, its Builder's next %d, the repository's %d\n%s", name, a, b, c, w.logged.String())
		}
		for _, tk := range []*ticket.Ticket{own, next} {
			must(t, os.WriteFile(filepath.Join(record, "end-"+tk.ID), nil, 0o644))
		}
		w.awaitEnds()
	}
}

// What was said of a ticket goes by the walk as it ended: a Builder's first
// ticket whose lock turns not known once the queue is read keeps its reason, and
// gives the turn to the next, whose own goes once the first is judged again.
func TestWhatWasSaidGoesByTheWalkAsItEnded(t *testing.T) {
	w := newWaitWorld(t)
	first, second := w.file("b", "first", true), w.file("b", "second", false)
	w.hold(HoldRefused, time.Time{})
	w.tick()
	was, mend := listAtPick, func() {}
	t.Cleanup(func() { listAtPick = was })
	listAtPick = func(ix *ticket.Index, f ticket.Filter) ([]*ticket.Entry, error) {
		defer func() { mend = notKnown(t, w.s.o.Paths.TicketLock("p", first.ID)) }()
		return was(ix, f)
	}
	for turn := 1; turn <= 2; turn++ {
		w.tick()
		if a, b := w.said(first.ID), w.said(second.ID); len(a) != 1 || len(b) != turn || w.s.standing[first.ID] == nil {
			t.Fatalf("the first's lock not known: it said %d times and the second %d, want 1 and %d", len(a), len(b), turn)
		}
		mend()
		list := listAtPick
		listAtPick = was
		w.tick()
		listAtPick = list
		if len(w.said(first.ID)) != 1 || w.s.standing[second.ID] != nil {
			t.Fatalf("the first judged again: it said %d times, the second's reason kept %v", len(w.said(first.ID)), w.s.standing[second.ID])
		}
	}
}

// Once a gate-again owed or a ticket has found no place, nothing after it in the
// tick starts, though a place comes free a moment later.
func TestNoStartPassesOneThatFoundNoPlace(t *testing.T) {
	w := newWaitWorld(t)
	starts := w.refusing("busy")
	w.s.cap = 1
	owed, tk, marked := w.owing("e", "owed"), w.file("f", "ready", false), startForms()["a shadow"].ready(w)
	candidates, debts, err := w.s.candidates()
	must(t, err)
	shadows := w.s.shadowsOwed()
	for name, ask := range map[string]func(){
		"a gate-again": func() { w.s.startOwed(t.Context(), w.ch, debts) },
		"a ticket":     func() { w.s.startQueue(w.ch, candidates) },
	} {
		w.s.full = false
		place := takePlaceOf(t, w.s.o.Paths, 100)
		ask()
		place.Close()
		w.s.startQueue(w.ch, candidates)
		w.s.startShadows(w.ch, shadows)
		if a, b, c := starts(owed.ID), starts(tk.ID), starts(marked.ID); a+b+c != 0 {
			t.Errorf("after %s found no place: the gate-again started %d times, the ticket %d, the shadow %d", name, a, b, c)
		}
	}
	w.tick()
	if starts(owed.ID) != 1 {
		t.Errorf("at the next tick the gate-again did not take the place\n%s", w.logged.String())
	}
}

// A start refused because a lock that the daemon reads as free cannot be
// written waits a minute, and twice as long at each such refusal in a row to 15
// minutes, in each form of a start: another's start goes on at every tick,
// no other start waits, no ticket is told, and what is owed stays owed. Once a
// start gets past that refusal the wait is gone.
func TestARefusalForALockOutOfReachWaitsLongerEachTime(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a file of any mode")
	}
	for name, form := range startForms() {
		w := newWaitWorld(t)
		starts := w.refusing("busy")
		tk, other := form.ready(w), w.file("f", "another's", false)
		lock := form.lock(w.s.o.Paths, "p", tk.ID)
		must(t, takeLockAt(t, lock, "").Close())
		must(t, os.Chmod(lock, 0o400))
		text, err := os.ReadFile(w.s.program.Path)
		must(t, err)
		w.programOf(strings.Replace(strings.TrimPrefix(string(text), "#!/bin/sh\n"), "echo 'error", fmt.Sprintf("[ $2 = %s ] && [ ! -w '%s' ] && echo '{\"error\":{\"code\":\"%s\",\"message\":\"no\"}}' >&2 && exit %d\necho 'error", tk.ID, lock, run.CodeRunLockUnusable, run.BusyExit), 1))
		w.tick()
		for i, wait := range []time.Duration{1, 2, 4, 8, 15, 15} {
			before := starts(other.ID)
			w.clk.Advance(wait*time.Minute - time.Second)
			w.tick()
			early := starts(tk.ID)
			w.clk.Advance(time.Second)
			w.tick()
			if n := starts(tk.ID); early != i+1 || n != i+2 || starts(other.ID) != before+2 {
				t.Fatalf("%s after %d refusals: started %d times before %d minutes were over and %d after\n%s", name, i+1, early, wait, n, w.logged.String())
			}
		}
		if key := keyOf(tk.ID, form.builder == "c"); !slices.Equal(w.s.waiting(), []string{key}) || w.read(tk.ID).GateAgainOwed != tk.GateAgainOwed || !w.s.backedOff(key) || len(w.told(tk.ID)) != 0 {
			t.Errorf("%s: waiting %v, the ticket %+v", name, w.s.waiting(), w.read(tk.ID))
		}
		must(t, os.Chmod(lock, 0o600))
		w.clk.Advance(15 * time.Minute)
		before := starts(tk.ID)
		w.tick()
		_ = starts(tk.ID) // its end handled
		w.tick()
		if n := starts(tk.ID); n != before+2 {
			t.Errorf("%s, its lock mended: started %d times at two ticks, want twice\n%s", name, n-before, w.logged.String())
		}
	}
}

// The wait begins at each code of a lock or a place out of reach, and a start
// that got past the refusal has it begin at the first minute again.
func TestTheWaitBeginsAtEachCodeOutOfReachAndAnewAfterAStart(t *testing.T) {
	refusal := exec.Command("sh", "-c", fmt.Sprintf("exit %d", run.BusyExit))
	if err := refusal.Run(); refusal.ProcessState == nil {
		t.Fatal(err)
	}
	for _, code := range []cli.ErrorCode{run.CodeRunLockUnusable, run.CodeRunLockUnreadable, run.CodeOlderSaasyLockUnreadable, lanes.CodeRunPlaceUnusable, lanes.CodeRunPlaceUnreadable, lanes.CodeMachineLanesNotCounted, lanes.CodeRunPlaceFlagRefused} {
		w := newWaitWorld(t)
		refused, claimed := &child{Ticket: "ex-1111111", errCode: code, wait: refusal.ProcessState}, &child{Ticket: "ex-1111111", runID: pollRunA}
		var got []time.Duration
		for _, c := range []*child{refused, refused, claimed, refused} {
			got = append(got, w.s.backOff(c))
		}
		if !slices.Equal(got, []time.Duration{time.Minute, 2 * time.Minute, 0, time.Minute}) {
			t.Errorf("%s: waits %v", code, got)
		}
	}
}

// A run refused before its claim for what is its ticket's own waits, and is made
// again: whether its ticket holds a lane or none, and a shadow's alike.
func TestAHoldersRefusedStartWaitsAndIsNotHeld(t *testing.T) {
	w := newWaitWorld(t)
	starts := w.recording("echo 'error: the rules do not read' >&2\nexit 1")
	holder, none, marked := w.file("b", "holds a lane", false), w.file("e", "holds none", false), startForms()["a shadow"].ready(w)
	holdsLane(t, w.svc, holder.ID)
	all := []string{holder.ID, none.ID, marked.ID}
	started := func() (n []int) {
		for _, id := range all {
			n = append(n, starts(id))
		}
		return n
	}
	w.tick()
	for i, wait := range []time.Duration{time.Minute, 2 * time.Minute} {
		_ = started() // their ends handled
		w.clk.Advance(wait - time.Second)
		w.tick()
		early := started()
		w.clk.Advance(time.Second)
		w.tick()
		if n := started(); !slices.Equal(early, []int{i + 1, i + 1, i + 1}) || !slices.Equal(n, []int{i + 2, i + 2, i + 2}) {
			t.Errorf("refused %d times: started %v times before the wait of %s was over and %v after\n%s", i+1, early, wait, n, w.logged.String())
		}
	}
	for _, id := range all {
		if countLines(w.logged.String(), "its next start waits", id, "the rules do not read", "waits=2m0s") != 1 {
			t.Errorf("the second wait of %s is not in the log\n%s", id, w.logged.String())
		}
	}
}

// What was said of a full lane goes once no ticket waits for it, so that the next
// that does is said, though one whose own run fills it, not claimed yet, stays in
// the queue; and it stays while one waits.
func TestWhatWasSaidOfAFullLaneGoesOnceNoTicketWaitsForIt(t *testing.T) {
	w := newWaitWorld(t)
	starts := w.refusing("busy")
	first, second := w.file("b", "its run goes", false), w.file("c", "waits for that run", false)
	w.s.children.add(&child{Ticket: first.ID, Builder: "b"})
	for i, step := range []struct {
		status string // the second's
		said   int
	}{{ticket.StatusReady, 1}, {ticket.StatusReady, 1}, {ticket.StatusBacklog, 1}, {ticket.StatusReady, 2}, {ticket.StatusReady, 2}} {
		if w.read(second.ID).Status != step.status {
			_, err := w.svc.SetStatus(t.Context(), second.ID, step.status)
			must(t, err)
		}
		w.tick()
		if said := countLines(w.logged.String(), "no repo Builder lane is free on a repository"); said != step.said || starts(first.ID)+starts(second.ID) != 0 {
			t.Errorf("tick %d, the second %s: said %d times in all, want %d\n%s", i+1, step.status, said, step.said, w.logged.String())
		}
	}
}

// A walk reads a repository's holders once, however many of its tickets cannot
// start, and counts its own start after that. What is said of a full lane is
// said again once another holder follows, or the holder's status changes, and
// once a ticket waits again after none did.
func TestAWalkReadsARepositorysHoldersOnceAndSaysEachHolderOnce(t *testing.T) {
	w := newWaitWorld(t)
	starts := w.refusing("busy")
	reads, was := 0, lanesAtPick
	t.Cleanup(func() { lanesAtPick = was })
	lanesAtPick = func(p config.Paths, svc *ticket.Service, ch *charter.Charter, builder string, wait func(), going ...lanes.Going) (*lanes.Repo, error) {
		reads++
		return was(p, svc, ch, builder, wait, going...)
	}
	first, second := w.file("b", "first", false), w.file("c", "second", false)
	waits := []*ticket.Ticket{w.file("b", "third", false), w.file("c", "fourth", false)}
	set := func(id, status string, lane bool) {
		_, err := w.svc.Update(t.Context(), id, "a test's change", func(x *ticket.Ticket) error { x.Status, x.HoldsLane = status, lane; return nil })
		must(t, err)
	}
	for i, step := range []struct {
		change func()
		says   int
	}{
		{func() {}, 1}, // the walk's own start holds it
		{func() { set(first.ID, ticket.StatusFailed, true) }, 1},
		{func() {}, 0},
		{func() { set(first.ID, ticket.StatusDone, false); set(second.ID, ticket.StatusFailed, true) }, 1},
		{func() { set(second.ID, ticket.StatusInReview, true) }, 1},
		{func() {
			for _, tk := range waits {
				set(tk.ID, ticket.StatusBacklog, false)
			}
			w.tick()
			set(waits[0].ID, ticket.StatusReady, false)
		}, 1},
	} {
		step.change()
		reads = 0
		before := countLines(w.logged.String(), "no repo Builder lane is free on a repository")
		w.tick()
		if said := countLines(w.logged.String(), "no repo Builder lane is free on a repository") - before; reads != 1 || said != step.says {
			t.Errorf("step %d: %d reads, said %d times, want one and %d\n%s", i, reads, said, step.says, w.logged.String())
		}
	}
	// With the lane free, a look that fails starts none, and is said once.
	set(second.ID, ticket.StatusDone, false)
	closed, err := ticket.OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	must(t, err)
	must(t, closed.Close())
	unread := w.svc.As(config.ActorSaasy, "")
	unread.Index = closed
	lanesAtPick = func(p config.Paths, _ *ticket.Service, ch *charter.Charter, builder string, wait func(), going ...lanes.Going) (*lanes.Repo, error) {
		l, err := was(p, unread, ch, builder, wait, going...)
		if err == nil || cli.ValuesOf(err).Code != lanes.CodeRepoLanesUnread {
			t.Errorf("the look over an index that is closed: %v", err)
		}
		return l, err
	}
	w.tick()
	w.tick()
	if n := countLines(w.logged.String(), "the repo Builder lanes of a repository could not be looked at"); n != 1 {
		t.Errorf("the failed look is said %d times\n%s", n, w.logged.String())
	}
	if n := starts(first.ID) + starts(second.ID) + starts(waits[0].ID) + starts(waits[1].ID); n != 1 {
		t.Errorf("%d starts beside one lane, want the first walk's alone", n)
	}
}

// While the run that is to take a repository's last lane has not claimed yet, the
// wait of the others is said once and not at each tick, whichever of them the
// queue has first, and so it is where each such run is refused and the next tick
// starts another; it is said again once the run has claimed, by its new reason,
// and once the lane was free and another ticket took it.
func TestTheWaitForALaneThatARunHasNotClaimedYetIsSaidOnce(t *testing.T) {
	const wait = "no repo Builder lane is free on a repository"
	w := newWaitWorld(t)
	record := standIn(t, w.s)
	first := w.file("b", "first", false)
	w.file("c", "behind it", false)
	says := func(when string, want int) {
		t.Helper()
		for range 3 {
			w.tick()
		}
		if n := countLines(w.logged.String(), wait); n != want {
			t.Errorf("%s: the wait was said %d times over three ticks more, want %d\n%s", when, n, want, w.logged.String())
		}
	}
	says("a run going that has not claimed", 1)
	if !w.s.children.Running(first.ID) {
		t.Fatalf("the first's run does not go, so nothing was shown\n%s", w.logged.String())
	}
	w.file("c", "before it", true)
	says("another ticket put before its own in the queue", 1)
	_, err := w.svc.Update(t.Context(), first.ID, "claimed", func(x *ticket.Ticket) error { x.Status, x.HoldsLane = ticket.StatusClaimed, true; return nil })
	must(t, err)
	says("the run has claimed", 2)
	must(t, os.WriteFile(filepath.Join(record, "end-"+first.ID), nil, 0o644))
	w.awaitEnds()
	_, err = w.svc.Update(t.Context(), first.ID, "closed", func(x *ticket.Ticket) error { x.Status = ticket.StatusDone; return nil })
	must(t, err)
	says("the lane was let go of and taken by the next", 3)

	w = newWaitWorld(t)
	starts := w.refusing("busy")
	first = w.file("b", "first", false)
	w.file("c", "behind it", false)
	for i := range 3 {
		w.tick()
		if n := starts(first.ID); n != i+1 {
			t.Fatalf("the refused run was started %d times at %d ticks\n%s", n, i+1, w.logged.String())
		}
	}
	if n := countLines(w.logged.String(), wait); n != 1 {
		t.Errorf("each run refused before its claim: the wait was said %d times, want once\n%s", n, w.logged.String())
	}
}

// A gate-again is owed on the machine that keeps its run alone, before any
// ticket that holds no lane, and while that run is still the ticket's latest: a
// person's own run that fails after it takes the debt with it, unsaid.
func TestAGateAgainIsOwedWhileItsRunIsTheTicketsLatestHere(t *testing.T) {
	w := newWaitWorld(t)
	starts := w.refusing("busy")
	owed := w.owing("e", "owed")
	urgent := w.file("f", "urgent", true)
	w.s.cap = 1
	text, err := os.ReadFile(w.s.program.Path)
	must(t, err)
	goes := filepath.Join(t.TempDir(), "goes") // the one place stays taken until the tick has ended
	w.programOf(strings.Replace(strings.TrimPrefix(string(text), "#!/bin/sh\n"), "exit ", "while [ ! -f '"+goes+"' ]; do sleep 0.02; done; exit ", 1))
	w.tick()
	must(t, os.WriteFile(goes, nil, 0o644))
	if a, b := starts(owed.ID), starts(urgent.ID); a != 1 || b != 0 {
		t.Errorf("with one place: the gate-again started %d times, the urgent ticket %d", a, b)
	}
	w.s.cap = 5
	rec, err := w.svc.Store.ReadRun(owed.GateAgainOwed)
	must(t, err)
	rec.Machine = "host-b"
	must(t, w.svc.WriteRun(t.Context(), rec))
	w.tick()
	if n := starts(owed.ID); n != 1 || len(w.s.owedNow()) != 0 || w.read(owed.ID).GateAgainOwed == "" {
		t.Errorf("another machine's: started %d times in all, the ticket %+v", n, w.read(owed.ID))
	}
	mine := w.owing("b", "run by hand since")
	failAt(t, w.s.o.Paths, w.svc, mine, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f21", run.StageGate, true)
	w.tick()
	if got := w.read(mine.ID); starts(mine.ID) != 0 || got.GateAgainOwed != "" || len(w.told(mine.ID)) != 0 {
		t.Errorf("a person's run failed since: started %d times, the ticket %+v", starts(mine.ID), got)
	}
}

// A gate-again owed of another Builder's run than its ticket's is dropped at the
// first tick that has read the records, though the project is paused, no place is
// free, or the charter does not read; and one that a daemon's stop ended is owed
// still.
func TestAGateAgainIsDroppedWhateverHoldsTheStartsBack(t *testing.T) {
	for _, held := range []string{"a pause", "no place free", "the charter"} {
		w := newWaitWorld(t)
		tk := w.owing("b", "addressed elsewhere")
		w.address(tk.ID, "c")
		w.file("e", "what the charter is read for", false)
		switch held {
		case "a pause":
			_, err := w.svc.Pause(t.Context(), "a pause")
			must(t, err)
		case "no place free":
			w.s.cap = 1
			takePlaceOf(t, w.s.o.Paths, 100)
		}
		w.s.dispatch(t.Context())
		if said := w.told(tk.ID); len(said) != 1 || !strings.Contains(said[0], "drops the gate-again") || w.read(tk.ID).GateAgainOwed != "" || (w.s.charterSaid != "") != (held == "the charter") {
			t.Errorf("held by %s: said %q\n%s", held, said, w.logged.String())
		}
	}
	w := newWaitWorld(t)
	tk := w.owing("b", "its start stopped")
	w.programOf("exit 1")
	w.s.stopping.Store(true)
	w.s.launch(tk, run.Secrets{}, time.Hour, true)
	w.awaitEnds()
	if got := w.read(tk.ID); got.Version != tk.Version || got.GateAgainOwed == "" {
		t.Errorf("a gate-again the daemon's stop ended: %+v", got)
	}
}

// A holder whose latest record is missing, or does not read, is said once in the
// log with the cause, wherever it stands, and again once it read in between; one
// whose record names no pull request, and one with no run, are not said.
func TestAHolderWhoseLatestRecordDoesNotReadIsSaidOnce(t *testing.T) {
	for _, status := range []string{ticket.StatusFailed, ticket.StatusReady, ticket.StatusBlocked, ticket.StatusInReview} {
		w := newPollWorld(t)
		tk, bare := w.inReview("holds", pollRunA, pollPR), w.inReview("never opened one", pollRunB, "")
		for _, x := range []*ticket.Ticket{tk, bare} {
			_, err := w.svc.Update(t.Context(), x.ID, status, func(x *ticket.Ticket) error { x.HoldsLane = true; x.Status = status; return nil })
			must(t, err)
		}
		w.gh.set(pulls7, pullJSON(7, "open", false, ""))
		file := w.svc.Store.RunPath(pollRunA)
		text, err := os.ReadFile(file)
		must(t, err)
		said := func() int { return countLines(w.logged.String(), notActedOn, tk.ID, "cannot be read") }
		for i, broken := range []func() error{func() error { return os.Remove(file) }, func() error { return os.WriteFile(file, []byte("{"), 0o644) }} {
			must(t, broken())
			w.later(pollEvery)
			w.later(pollEvery)
			if n := said(); n != i+1 {
				t.Errorf("%s, broken %d times: said %d times\n%s", status, i+1, n, w.logged.String())
			}
			must(t, os.WriteFile(file, text, 0o644))
			w.later(pollEvery)
		}
		if n := countLines(w.logged.String(), notActedOn, bare.ID); n != 0 && status != ticket.StatusInReview {
			t.Errorf("%s: one with no pull request is said %d times", status, n)
		}
	}
}

// The merge of a ticket that holds a lane is seen wherever the ticket stands,
// and moves it once no run of it goes here. A close is written once on a failed
// one, and changes neither one owed a gate-again nor one a person made ready.
func TestTheMergeOfATicketThatHoldsALaneIsSeenWhereverItStands(t *testing.T) {
	for _, row := range []struct {
		status        string
		owed, returns bool
	}{{status: ticket.StatusFailed}, {status: ticket.StatusFailed, owed: true}, {status: ticket.StatusReady}, {status: ticket.StatusReady, returns: true}, {status: ticket.StatusBlocked}} {
		for _, merged := range []bool{true, false} {
			w := newPollWorld(t)
			tk := w.inReview("rests", pollRunA, pollPR)
			tk, err := w.svc.Update(t.Context(), tk.ID, row.status, func(x *ticket.Ticket) error {
				x.Status, x.HoldsLane = row.status, true
				if row.owed {
					x.GateAgainOwed = pollRunA
				}
				if row.returns {
					x.ReturnedBy = pollRunA
				}
				return nil
			})
			must(t, err)
			w.gh.set(pulls7, pullJSON(7, "closed", merged, `,"merged_at":"2026-10-17T10:00:00Z","merged_by":{"login":"mayor"}`))
			going := takeLockAt(t, w.p.TicketLock("p", tk.ID), "")
			w.s.poll(t.Context())
			if got := w.ticket(tk.ID); got.Version != tk.Version {
				t.Errorf("%+v, merged %v: moved to %s while a run of it goes", row, merged, got.Status)
			}
			must(t, going.Close())
			w.later(Tick)
			w.later(pollEvery)
			got := w.ticket(tk.ID)
			want, wrote := ticket.StatusDone, 1
			if !merged {
				want, wrote = ticket.StatusFailed, 1
				if row.owed || row.status == ticket.StatusReady && !row.returns {
					want, wrote = row.status, 0
				}
			}
			if got.Status != want || got.HoldsLane == merged || got.Version != tk.Version+wrote {
				t.Errorf("%+v, merged %v: %s at version %d, from %d; want %s\n%s", row, merged, got.Status, got.Version, tk.Version, want, w.logged.String())
			}
		}
	}
}
