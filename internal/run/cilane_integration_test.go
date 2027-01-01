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
	"github.com/saasyville/saasy-cli/internal/vcs"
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
		select {
		case <-done:
			t.Fatalf("the run ended before it waited for a CI lane: %+v, %v", res, err)
		default:
		}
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
						if err := os.Rename(remote, remote+".away"); err != nil {
							t.Error(err)
						}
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

// laneTries is a run that waits for a CI lane, its records a real repository with
// an origin, and what it warns of as it tries to bring the wait's start there.
type laneTries struct {
	*ciWait
	svc          *ticket.Service
	warned       *lines
	remote, lock string
}

func newLaneTries(t *testing.T) laneTries {
	t.Helper()
	testutil.RequireGit(t)
	svc, a, _ := blockedAt(t)
	dir, remote := svc.Store.Dir, testutil.BareRemote(t)
	noError(t, vcs.Init(t.Context(), dir))
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "the records")
	testutil.Git(t, dir, "remote", "add", "origin", remote)
	testutil.Git(t, dir, "push", "-q", "origin", "HEAD:main")
	a.own.Repo = &vcs.Repo{Dir: dir, Name: "tester", Email: "tester@host-a", Held: true, Origin: remote}
	a.rec.CIWaits = []ticket.CIWait{{From: a.now()}}
	warned := &lines{}
	a.warn = warned.add
	w := &ciWait{a: a, own: a.own, warned: map[string]bool{}, stuck: map[ticket.OriginStep]bool{}}
	return laneTries{w, svc, warned, remote, filepath.Join(dir, ".git", "index.lock")}
}

// unreachable has every fetch from here on fail, and locked every commit until
// unlocked.
func (l laneTries) unreachable(t *testing.T) {
	t.Helper()
	noError(t, os.Rename(l.remote, l.remote+".away"))
}

func (l laneTries) locked(t *testing.T)   { t.Helper(); noError(t, os.WriteFile(l.lock, nil, 0o600)) }
func (l laneTries) unlocked(t *testing.T) { t.Helper(); noError(t, os.Remove(l.lock)) }

// sends makes a try, and holds what it warns of to one text that says each of says
// and none of not, or to nothing where says is empty.
func (l laneTries) sends(t *testing.T, try string, says []string, not ...string) {
	t.Helper()
	before := len(l.warned.with(""))
	l.send()
	said := l.warned.with("")[before:]
	if len(said) != min(len(says), 1) {
		t.Fatalf("%s: warned %q", try, said)
	}
	for _, line := range said {
		testutil.SaysEach(t, try, line, says...)
		for _, text := range not {
			if strings.Contains(line, text) {
				t.Errorf("%s: %q says %q", try, line, text)
			}
		}
	}
}

// A try that finds that the run has ended says so, and apart from that the fetch
// that failed in the same try. It is the last.
func TestATryThatFindsTheRunEndedSaysTheFailedFetchToo(t *testing.T) {
	t.Parallel()
	l := newLaneTries(t)
	ended, err := l.svc.Store.ReadRun(boundRun)
	noError(t, err)
	at := ended.StartedAt.Add(time.Minute)
	ended.EndedAt, ended.Status, ended.Failure = &at, ticket.StatusFailed, &ticket.RunFailure{Stage: "run", Reason: "its machine was not heard of"}
	noError(t, l.svc.Store.WriteRun(ended))
	l.unreachable(t)
	l.send()
	over, fetch := l.warned.with("say that this run has ended"), l.warned.with("git fetch")
	if len(l.warned.with("")) != 2 || len(over) != 1 || len(fetch) != 1 || strings.Contains(fetch[0], "has ended") || strings.Contains(fetch[0], "tries again") || !l.settled {
		t.Errorf("the tries are over %v; warned %q", l.settled, l.warned.said)
	}
}

// A commit that fails beside a pull whose failure was said before is said, alone,
// and once.
func TestACommitThatFailsBesideAPullSaidBeforeIsSaid(t *testing.T) {
	t.Parallel()
	l := newLaneTries(t)
	l.unreachable(t)
	l.sends(t, "the fetch fails", []string{"git fetch", "tries again"}, "index.lock")
	l.locked(t)
	l.sends(t, "the commit fails too", []string{"index.lock", "tries again"}, "git fetch")
	l.sends(t, "both fail again", nil)
}

// A commit that fails again after a try that did commit is said again, though that
// try's pull had failed, and the pull's failure, which no try got past, is not.
func TestACommitThatFailsAgainAfterATryThatCommittedIsSaidAgain(t *testing.T) {
	t.Parallel()
	l := newLaneTries(t)
	l.unreachable(t)
	l.locked(t)
	l.sends(t, "both fail", []string{"git fetch", "index.lock"})
	l.unlocked(t)
	l.sends(t, "the commit is made", nil)
	l.locked(t)
	l.sends(t, "the commit fails again", []string{"index.lock"}, "git fetch")
}

// A run that a person starts goes through to its end while a check of another
// project's merged tests holds the machine's lock: a daemon's runs alone wait for
// that.
func TestARunThatAPersonStartsIsNotHeldBackByTheLockOfTheCheck(t *testing.T) {
	t.Parallel()
	row := formRows()[0]
	s, tk := row.ready(t)
	heldLock(t, s.p, anotherCall().line())
	if res, err := row.start(t, s.driver, tk.ID); err != nil || res.Status != row.ends {
		t.Errorf("beside the check the run ended with %+v, %v", res, err)
	}
	if look := ReadFailToPassLock(s.p); look.State != LockHeld {
		t.Errorf("the lock was let go of while the run went, so nothing is shown: %+v", look)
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
