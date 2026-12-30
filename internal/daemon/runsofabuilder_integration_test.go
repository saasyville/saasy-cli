//go:build integration

package daemon

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A daemon started over several runs of one Builder, each known by its own
// lock, and over a run that an older saasy started, which holds its Builder's.

// secondRun is another run, beside leftRun, that a daemon before the one under
// test left.
const secondRun = "33333333-4444-4555-8666-777777777778"

// Two runs of one Builder are adopted at one start, each counted once under
// the cap: the first, an older saasy's, by its adoption, and the second by the
// machine's place it holds. The first then ends as a run does, its own lock file removed a moment before
// its process goes, over several looks at it: that is said as its end and as
// nothing else, the other goes on, still counted, and the room it left is
// another Builder's ticket's.
func TestTwoRunsOfOneBuilderAreAdoptedAndEndApart(t *testing.T) {
	was := adoptedPoll
	adoptedPoll = 50 * time.Millisecond
	t.Cleanup(func() { adoptedPoll = was })
	d := newDispatcher(t, []string{"b", "c"}, 2)
	tb, tb2 := d.file("b", "ends first", false, ticket.PriorityNormal), d.file("b", "goes on", false, ticket.PriorityNormal)
	tc := d.file("c", "c's", false, ticket.PriorityHigh)
	d.mode(tc.ID, "claim")
	plantRecord(t, d.p, tb, leftRun, d.clock.Now(), nil)
	plantRecord(t, d.p, tb2, secondRun, d.clock.Now(), nil)
	first, second := startLiveRun(t, d.p, "b", leftRun, false), startLiveRun(t, d.p, "b", secondRun, false)
	takePlaceOf(t, d.p, second.pid)
	d.start()
	if d.server.children.Count() != 2 || !d.server.children.Running(tb.ID) || !d.server.children.Running(tb2.ID) || d.server.counted(t) != 2 {
		t.Fatalf("the adoptions: %d children, want both runs, counted %d\n%s", d.server.children.Count(), d.server.counted(t), d.logged.String())
	}
	d.tick()
	if d.started(tc.ID) {
		t.Fatal("a run was started past the cap of two, which both runs adopted fill")
	}

	if err := os.Remove(d.p.RunLock("p", "b", leftRun)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * adoptedPoll)
	first.end(t)
	d.await("the first run's end", func() bool { return !d.server.children.Running(tb.ID) })
	d.tick()
	d.await("c's ticket in the room the first left", func() bool { return d.started(tc.ID) })
	if log := d.logged.String(); d.server.children.Count() != 2 || !d.server.children.Running(tb2.ID) || second.termed() || second.ended() || said(log, "adopted run ended", "run="+leftRun) != 1 || said(log, "adopted run ended") != 1 || strings.Contains(log, "lock file is not there") {
		t.Errorf("after the first run's end: %d children, the second still one %v, signalled %v, ended %v\n%s", d.server.children.Count(), d.server.children.Running(tb2.ID), second.termed(), second.ended(), log)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
	if !second.termed() || !second.ended() {
		t.Errorf("the second run was not stopped with the daemon: signalled %v, ended %v", second.termed(), second.ended())
	}
}

// A run that an older saasy started holds its Builder's lock alone. A daemon
// started over one finds it, adopts it as its own, and counts it; neither its
// Builder's real ticket nor another shadow of its Builder's is started while
// it goes, and nothing is said of them. Once it has ended each is started, and
// the lock file is left, since another run of that saasy may be opening it.
func TestARunOfAnOlderSaasyIsAdoptedAndItsBuildersOthersWait(t *testing.T) {
	d, _ := shadowWorld(t, "", "", "b", "c")
	const otherReal = "55555555-6666-4777-8888-999999999912"
	marked, older := d.markedClaimed("b", "c", realRun, inBatch), d.markedClaimed("b", "c", otherReal, inBatch)
	own := d.file("c", "c's own", false, ticket.PriorityNormal)
	holdsLane(t, d.mayor, own.ID) // or it would wait for a lane, and not for the older run
	key := marked.ID + "-shadow"
	d.mode(own.ID, "claim")
	d.mode(key, "claim")
	plantRecord(t, d.p, older, shadowTries[0], d.clock.Now(), func(r *ticket.RunRecord) {
		r.Builder, r.Attempt, r.ShadowOf = "c", ticket.AttemptShadow, otherReal
	})
	l := startLiveRunOn(t, d.p, d.p.BuilderLock("p", "c"), shadowTries[0], false)
	d.start()
	d.tick()
	if log := d.logged.String(); d.server.children.Count() != 1 || !d.server.children.RunningShadow(older.ID) || said(log, "run adopted", "run="+shadowTries[0]) != 1 {
		t.Fatalf("the older run: %d children\n%s", d.server.children.Count(), log)
	}
	if log := d.logged.String(); d.started(own.ID) || d.started(key) || strings.Contains(log, own.ID) || said(log, marked.ID, "shadow") != 0 {
		t.Fatalf("beside the older run of c's: its own ticket started %v, its shadow of another %v\n%s", d.started(own.ID), d.started(key), log)
	}
	l.end(t)
	d.await("the older run's end", func() bool { return !d.server.children.RunningShadow(older.ID) })
	d.tick()
	d.await("both of c's others", func() bool { return d.started(own.ID) && d.started(key) })
	if _, err := os.Lstat(d.p.BuilderLock("p", "c")); err != nil {
		t.Errorf("the older run's lock file: %v", err)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Each rule that fails a dead run asks for the lock of the run it judges:
// while other runs of the same Builders go, b's run that died before the start
// is failed at it, and so are, at the first tick, c's dead shadow and b's run
// that is past its bound by the records; and the runs that go are left alone,
// b's own past its bound too among them.
func TestADeadRunIsFailedWhileItsBuildersOtherRunGoes(t *testing.T) {
	d, _ := shadowWorld(t, "", "", "b", "c")
	const overdueRun, overdueGoing, shadowGoing = "33333333-4444-4555-8666-777777777779", "33333333-4444-4555-8666-77777777777a", "33333333-4444-4555-8666-77777777777b"
	now := d.clock.Now()
	dead := d.file("b", "dead at the start", false, ticket.PriorityNormal)
	d.plantDead(dead, leftRun, "host-a", now, nil)
	// b's run that goes: started by hand, so that it is left past its bound.
	going := d.file("b", "goes on past its bound", false, ticket.PriorityNormal)
	d.plantDead(going, overdueGoing, "host-a", now, func(r *ticket.RunRecord) { r.Unattended = false })
	goes := startLiveRun(t, d.p, "b", overdueGoing, false)
	// c's shadow that goes, and its dead one.
	marked, other := d.markedClaimed("b", "c", realRun, inBatch), d.markedClaimed("b", "c", secondRun, inBatch)
	shadow := func(tk *ticket.Ticket, runID, real string) *ticket.RunRecord {
		return plantRecord(t, d.p, tk, runID, now, func(r *ticket.RunRecord) {
			r.Builder, r.Attempt, r.ShadowOf = "c", ticket.AttemptShadow, real
		})
	}
	shadow(other, shadowGoing, secondRun)
	shadowGoes := startLiveRun(t, d.p, "c", shadowGoing, false)
	deadShadow := shadow(marked, shadowTries[0], realRun)
	if err := d.mayor.WriteRun(t.Context(), deadShadow); err != nil {
		t.Fatal(err)
	}
	d.start()
	status := func(runID string) string {
		rec, err := d.server.svc.Store.ReadRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		return rec.Status
	}
	if status(leftRun) != ticket.StatusFailed || said(d.logged.String(), "a dead run's ticket is failed", leftRun) != 1 || status(shadowTries[0]) != ticket.StatusFailed {
		t.Errorf("at the start: b's dead run %s, c's dead shadow %s\n%s", status(leftRun), status(shadowTries[0]), d.logged.String())
	}
	if !d.server.children.RunningShadow(other.ID) || shadowGoes.termed() || shadowGoes.ended() {
		t.Errorf("c's shadow that goes: signalled %v, ended %v\n%s", shadowGoes.termed(), shadowGoes.ended(), d.logged.String())
	}

	overdue := d.file("b", "past its bound", false, ticket.PriorityNormal)
	d.plantDead(overdue, overdueRun, "host-a", now, nil)
	d.clock.Advance(10*time.Minute + deadPast + time.Second)
	d.tick()
	if status(overdueRun) != ticket.StatusFailed {
		t.Errorf("past its bound: b's dead run %s\n%s", status(overdueRun), d.logged.String())
	}
	if log := d.logged.String(); status(overdueGoing) == ticket.StatusFailed || said(log, "a run past its bound still holds its run lock here", overdueGoing) != 1 || goes.termed() || goes.ended() {
		t.Errorf("b's run that goes, past its bound: %s, signalled %v, ended %v\n%s", status(overdueGoing), goes.termed(), goes.ended(), log)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}
