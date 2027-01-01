//go:build integration

package run

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// waitingForm is a run of row's form started while another project's job holds
// the machine's CI lane, once it waits for it; end is what it returned.
func waitingForm(t *testing.T, ctx context.Context, row formRow) (s *scratch, tk *ticket.Ticket, wait ticket.CIWait, release func() error, pass func(time.Duration), end func() (Result, error)) {
	t.Helper()
	s, tk = row.ready(t)
	held := laneHeld(t, s.p)
	t.Cleanup(func() { held.Close() })
	var said lines
	var passed atomic.Int64
	s.driver.Say = said.add
	s.driver.now = func() time.Time { return time.Now().UTC().Add(time.Duration(passed.Load())) }
	s.driver.Gate = laneGate{commands: func() {
		if laneFree(t, s.p) {
			t.Error("the gate's commands go with no lane held")
		}
	}}
	var res Result
	var err error
	done := make(chan bool)
	go func() {
		defer close(done)
		res, err = s.driver.Start(ctx, tk.ID, row.again, row.shadow())
	}()
	until(t, "the run waits for the CI lane", func() bool {
		for _, id := range s.runs() {
			if r, err := s.svc.Store.ReadRun(id); err == nil && len(r.CIWaits) > 0 {
				wait = r.CIWaits[0]
			}
		}
		return !wait.From.IsZero()
	})
	if len(said.with("held: project other")) != 1 {
		t.Errorf("said as it waits: %q", said.said)
	}
	return s, tk, wait, held.Close, func(d time.Duration) { passed.Add(int64(d)) }, func() (Result, error) { <-done; return res, err }
}

// Each form of a run waits for a CI lane before its gate's commands, its ticket
// where a going gate leaves it, and gives the lane back; a wait longer than its
// whole time limit, by the wall clock, fails none.
func TestEachFormOfARunTakesACILaneForItsGateAndGivesItBack(t *testing.T) {
	t.Parallel()
	for _, row := range formRows() {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			s, tk, wait, release, pass, end := waitingForm(t, t.Context(), row)
			at := ticket.StatusVerifying
			if row.shadow() != "" {
				at = ticket.StatusInReview
			}
			if got := s.read(tk.ID); wait.To != nil || got.Status != at {
				t.Errorf("while it waits: %+v, the ticket %s, want %s", wait, got.Status, at)
			}
			kind := map[bool]string{false: "30-", true: "40-"}[row.shadow() != ""]
			if left := queueLeft(t, s.p); len(left) != 1 || !strings.HasPrefix(filepath.Base(left[0]), kind) {
				t.Errorf("the queue holds %v, want one entry of %s", left, kind)
			}
			pass(11 * time.Hour)
			noError(t, release())
			res, err := end()
			if err != nil || res.Status != row.ends {
				t.Fatalf("the run that waited: %+v, %v", res, err)
			}
			rec, err := s.svc.Store.ReadRun(res.RunID)
			if err != nil || len(rec.CIWaits) != 1 || rec.CIWaits[0].To == nil || rec.CIWaits[0].To.Sub(rec.CIWaits[0].From) < 11*time.Hour {
				t.Errorf("its record's waits: %+v, %v", rec, err)
			}
			untilFree(t, s.p)
		})
	}
}

// Another clone of the records sees a run's wait while it goes on, and its
// ticket as it was: at once where another machine had moved origin on, and at a
// later try where origin could not be reached as the wait started.
func TestAWaitForACILaneIsSeenFromAnotherCloneWhileItGoesOn(t *testing.T) {
	t.Parallel()
	for name, away := range map[string]bool{"origin moved on": false, "origin could not be reached": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var remote, other string
			row := formRows()[0]
			ready := row.ready
			row.ready = func(t *testing.T) (*scratch, *ticket.Ticket) {
				s, tk := ready(t)
				remote = withOrigin(t, s)
				other = testutil.CloneOf(t, remote)
				work := s.session.work
				s.session.work = func(spec runner.RunSpec) {
					work(spec)
					if away {
						_ = os.Rename(remote, remote+".away") // else no failed fetch is told
						return
					}
					testutil.Git(t, other, "pull", "-q", "--ff-only", "origin", "main")
					testutil.Git(t, other, "commit", "-q", "--allow-empty", "-m", "another machine's write")
					testutil.Git(t, other, "push", "-q", "origin", "main")
				}
				return s, tk
			}
			s, tk, _, release, pass, end := waitingForm(t, t.Context(), row)
			if away {
				noError(t, os.Rename(remote+".away", remote))
				pass(ciSendAgain)
			}
			there := ticket.Store{Dir: other}
			seen := func() []ticket.CIWait {
				testutil.Git(t, other, "pull", "-q", "--ff-only", "origin", "main")
				rec, err := there.ReadRun(s.runs()[0])
				if err != nil {
					return nil
				}
				return rec.CIWaits
			}
			until(t, "the other clone sees the wait", func() bool { return len(seen()) == 1 })
			if got, err := there.ReadTicket(tk.ID); seen()[0].To != nil || err != nil || got.Status != ticket.StatusVerifying {
				t.Errorf("the other clone sees the wait %+v, the ticket %+v, %v", seen(), got, err)
			}
			noError(t, release())
			res, err := end()
			fetches := strings.Count(strings.Join(res.Warnings, "\n"), "git fetch")
			if err != nil || res.Status != row.ends || fetches != map[bool]int{true: 1}[away] {
				t.Fatalf("the run that waited: %+v, %v; want a failed fetch told once", res, err)
			}
			if waits := seen(); len(waits) != 1 || waits[0].To == nil {
				t.Errorf("once it ended the other clone sees %+v", waits)
			}
		})
	}
}

// A shadow and its gate-again that get no CI lane in time fail at their gate for
// that cause, to be judged again, their branch at origin; and one stopped while
// it waits fails there by the stop.
func TestAShadowThatGetsNoCILaneFailsAtItsGate(t *testing.T) {
	t.Parallel()
	for _, row := range formRows() {
		if row.shadow() == "" {
			continue
		}
		for _, cause := range []string{ticket.CauseCIWait, ticket.CauseInterrupt} {
			t.Run(row.name+", "+cause, func(t *testing.T) {
				t.Parallel()
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				s, tk, _, _, pass, end := waitingForm(t, ctx, row)
				says := "the run got no CI lane in 12h0m0s"
				if cause == ticket.CauseInterrupt {
					says = "the run was interrupted. its commit was pushed"
					stop()
				} else {
					pass(12 * time.Hour)
				}
				res, err := end()
				if err == nil || res.Status != ticket.StatusFailed || res.Failure == nil || res.Failure.Stage != StageGate || res.Failure.Cause != cause || !strings.Contains(res.Failure.Reason, says) {
					t.Fatalf("%+v, %v", res, err)
				}
				rec, err := s.svc.Store.ReadRun(res.RunID)
				if err != nil || Judge(rec).Verdict != VerdictGateAgain || len(rec.Gate) != 0 || rec.CIWaits[0].To == nil || !s.onRemote("shadow/web/"+tk.ID) || len(queueLeft(t, s.p)) != 0 {
					t.Errorf("its record: %+v, %v", rec, err)
				}
			})
		}
	}
}
