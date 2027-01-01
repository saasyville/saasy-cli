package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// ciWaits are a run's waits for a CI lane, from an hour of its start on, and how
// much later its time limit is over for them: as long as each took, and as long
// as a run may wait for one with no end.
var ciWaits = []struct {
	name  string
	took  []time.Duration
	open  bool
	later time.Duration
}{
	{"waits that ended", []time.Duration{3 * time.Hour, time.Minute}, false, 3*time.Hour + time.Minute},
	{"a wait with no end", []time.Duration{time.Hour}, true, time.Hour + 12*time.Hour},
}

func waitsOf(started time.Time, took []time.Duration, open bool) (waits []ticket.CIWait) {
	from := started.Add(time.Hour)
	for _, d := range took {
		to := from.Add(d)
		waits = append(waits, ticket.CIWait{From: from, To: &to})
		from = to.Add(time.Second)
	}
	if open {
		waits = append(waits, ticket.CIWait{From: from})
	}
	return waits
}

// at runs look a second before the daemon's clock has moved on by d, and again
// when it has: only then may it find the run past its bound.
func at(t *testing.T, clk *clock, d time.Duration, look func() bool) {
	t.Helper()
	clk.Advance(d - time.Second)
	if look() {
		t.Errorf("a run is past its bound a second before %s", d)
	}
	clk.Advance(time.Second)
	if !look() {
		t.Errorf("a run is not past its bound at %s", d)
	}
}

// The backstop adds a run's waits to the bound of ten minutes that the daemon
// read at the pick, whatever time limit the run's own copy of its record says,
// and adds none where that copy does not read.
func TestTheBackstopLeavesARunsWaitsForACILaneOut(t *testing.T) {
	const bound, unread = 10 * time.Minute, "a copy that does not read"
	rows := slices.Insert(slices.Clone(ciWaits), 0, ciWaits[0])
	rows[0].name, rows[0].took, rows[0].later = "no wait", nil, 0
	for _, w := range rows {
		for says, limit := range map[string]time.Duration{"the pick's limit": bound, "a longer limit": 9 * time.Hour, "a shorter limit": 5 * time.Minute, unread: 0} {
			t.Run(w.name+", "+says, func(t *testing.T) {
				p, svc := recordsWithoutGit(t)
				tk, rec := hungRun(t, p, svc)
				s, clk, logged := daemonOver(t, p, svc)
				c, _, _ := launchHung(t, s, logged, tk, bound)
				limits, later := *rec.Limits, w.later
				limits.RunTimeout = config.Duration(limit)
				keptAs(t, p, rec, func(r *ticket.RunRecord) {
					r.Limits, r.CIWaits = &limits, waitsOf(r.StartedAt, w.took, w.open)
				})
				if says == unread {
					later = 0
					must(t, os.Truncate(filepath.Join(p.Run(backstopRun), "record.json"), 40))
				}
				at(t, clk, bound+later+backstopGrace, func() bool {
					s.backstop()
					return countLines(logged.String(), "run still going past its bound") > 0
				})
				if said := countLines(logged.String(), "could not be read, so no wait"); (says == unread) != (said > 0) {
					t.Errorf("said %d times that the copy does not read\n%s", said, logged.String())
				}
				s.children.KillAll()
				await(t, logged, "the killed child's end", c.hasEnded)
			})
		}
	}
}

func TestAnAdoptedRunsWaitsForACILaneAreLeftOut(t *testing.T) {
	for _, w := range ciWaits {
		t.Run(w.name, func(t *testing.T) {
			p, svc := recordsWithoutGit(t)
			s, clk, logged := daemonOver(t, p, svc)
			_, rec := hungRun(t, p, svc)
			pgid, _ := standingGroup(t)
			me := os.Getuid()
			s.procs = fakeProcs{pgid: {PID: pgid, PPID: 1, PGID: pgid, RUID: me, EUID: me, Started: clk.Now()}}
			rec.StartedAt = clk.Now()
			rec.CIWaits = waitsOf(rec.StartedAt, w.took, w.open)
			keepRecord(t, p, rec)
			lock := p.RunLock("p", "b", rec.RunID)
			s.adopt(run.RunLock{Builder: "b", RunID: rec.RunID, Path: lock}, run.LockHolder{RunID: rec.RunID, PID: pgid, Since: clk.Now()}, clk.Now(), rec)
			child := s.children.all()[0]
			at(t, clk, 10*time.Minute+w.later+backstopGrace, func() bool {
				s.backstop()
				return countLines(logged.String(), "run still going past its bound") > 0
			})
			takeLockAt(t, lock, "").Close()
			await(t, logged, "the adopted run's end, its lock free", child.hasEnded)
		})
	}
}

// A run that no process here is known of is judged by its record alone, this
// machine's by the records and by the copy it kept, which may have a wait that
// the records did not take, and another machine's by the records.
func TestARunJudgedByItsRecordAloneHasItsWaitsForACILaneLeftOut(t *testing.T) {
	for _, w := range ciWaits {
		for _, from := range []string{"this machine", "this machine, its copy alone", "another machine"} {
			t.Run(w.name+", "+from, func(t *testing.T) {
				p, svc := recordsWithoutGit(t)
				s, clk, logged := daemonOver(t, p, svc)
				machine := map[bool]string{true: "host-b", false: "host-a"}[from == "another machine"]
				tk, rec := leftDead(t, p, svc, "b", deadRun(31), machine, clk.Now())
				waited := *rec
				waited.CIWaits = waitsOf(rec.StartedAt, w.took, w.open)
				if from != "this machine, its copy alone" {
					must(t, svc.As(config.ActorSaasy, rec.RunID).WriteRun(t.Context(), &waited))
				}
				if machine == "host-a" {
					keepRecord(t, p, &waited)
				}
				at(t, clk, 10*time.Minute+w.later+deadPast, func() bool {
					s.failOverdue()
					got, err := svc.Store.ReadTicket(tk.ID)
					must(t, err)
					return got.Status != ticket.StatusInProgress
				})
				got, err := svc.Store.ReadRun(rec.RunID)
				if err != nil || got.Failure == nil || !strings.Contains(got.Failure.Reason, "its time limit of 10m0s") || !slices.EqualFunc(got.CIWaits, waited.CIWaits, func(a, b ticket.CIWait) bool { return a.From.Equal(b.From) }) {
					t.Errorf("the record: %+v, %v\n%s", got, err, logged.String())
				}
			})
		}
	}
}

// A shadow of another machine is dead, and its ticket's copies are kept for it
// no longer, once its time limit is over with its waits left out.
func TestAShadowsWaitsForACILaneAreLeftOutOfItsTimeAndItsCopies(t *testing.T) {
	for _, w := range ciWaits {
		t.Run(w.name, func(t *testing.T) {
			p, svc := recordsWithoutGit(t)
			svc.Builders = []string{"b", "c"}
			s, clk, logged := daemonOver(t, p, svc)
			tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "shadowed", Shadow: "c"})
			must(t, err)
			limits := config.Limits{RunTimeout: config.Duration(90 * time.Minute)}.WithDefaults()
			rec := &ticket.RunRecord{RunID: deadRun(32), Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptShadow, Status: ticket.StatusInProgress, StartedAt: clk.Now(), Machine: "host-b", Limits: &limits,
				BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: deadRun(33), BaseCommit: strings.Repeat("a", 40), CIWaits: waitsOf(clk.Now(), w.took, w.open)}}
			must(t, svc.As(config.ActorSaasy, rec.RunID).WriteRun(t.Context(), rec))
			at(t, clk, 90*time.Minute+w.later+deadPast, func() bool {
				return !strings.Contains(keptForShadow(tk, []*ticket.RunRecord{rec}, clk.Now(), false), "is in_progress within its bound of 1h30m0s, its waits for a CI lane left out")
			})
			// It is dead just after that time.
			clk.Advance(-time.Second)
			at(t, clk, 2*time.Second, func() bool { return s.settleShadow(rec).Status == ticket.StatusFailed })
			if t.Failed() {
				t.Log(logged.String())
			}
		})
	}
}
