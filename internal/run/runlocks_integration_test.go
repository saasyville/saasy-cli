//go:build integration

package run

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Whole runs beside others of their Builder and their ticket, and under pauses:
// what each refuses, leaves, and keeps from the others.

// refusedNotNow checks that err, as the command's start of a run gives it
// (Driver.Start), exits BusyExit under code.
func refusedNotNow(t *testing.T, what string, err error, code cli.ErrorCode) {
	t.Helper()
	var exit *cli.Exit
	if !errors.As(err, &exit) || exit.Code != BusyExit || exit.Values == nil || exit.Values.Code != code {
		t.Errorf("%s: %#v, want a refusal under %s with exit %d", what, err, code, BusyExit)
	}
}

// asItWas remembers the ticket, its records, its pull requests, the clones with
// no record, and the sessions started, and returns the check that a refused
// run, whose result is res, left them so.
func (s *scratch) asItWas(id string) func(what string, res Result) {
	s.t.Helper()
	before, runs, claims, sessions := s.read(id), len(s.runs()), len(s.transitions()), s.session.launched
	opened, clones := len(s.host.opened), s.unrecorded()
	return func(what string, res Result) {
		s.t.Helper()
		after := s.read(id)
		if res.RunID != "" || res.Status != "" || after.Version != before.Version || len(s.runs()) != runs || len(s.transitions()) != claims || s.session.launched != sessions {
			s.t.Errorf("%s: the refused run left something: %+v; the ticket %+v; %d records, was %d", what, res, after, len(s.runs()), runs)
		}
		if after.Status != before.Status || !reflect.DeepEqual(after.Comments, before.Comments) {
			s.t.Errorf("%s: the refused run changed its ticket, was %s: %+v", what, before.Status, after)
		}
		if left := s.unrecorded(); len(s.host.opened) != opened || !slices.Equal(left, clones) {
			s.t.Errorf("%s: %d pull requests, was %d; the clones with no record %q, was %q", what, len(s.host.opened), opened, left, clones)
		}
	}
}

// unrecorded lists the clones of the project's runs that have no record.
func (s *scratch) unrecorded() (clones []string) {
	s.t.Helper()
	for _, builder := range []string{"api", "web"} {
		entries, err := os.ReadDir(s.p.BuilderClones("proj", builder))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			s.t.Fatal(err)
		}
		for _, e := range entries {
			if _, err := os.Lstat(s.svc.Store.RunPath(e.Name())); errors.Is(err, os.ErrNotExist) {
				clones = append(clones, e.Name())
			} else if err != nil {
				s.t.Fatal(err)
			}
		}
	}
	return clones
}

// runFolders counts the runs' folders on the machine.
func (s *scratch) runFolders() int {
	s.t.Helper()
	entries, err := os.ReadDir(s.p.Runs())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.t.Fatal(err)
	}
	return len(entries)
}

// atTheHost calls do once, as the next run asks for its code host: after its
// first look at the pauses, and before it sets anything up.
func (s *scratch) atTheHost(do func()) {
	host := s.driver.Host
	s.driver.Host = func(remote string, hosts map[string]config.Host, secrets Secrets) (codehost.Host, codehost.Repo, error) {
		s.driver.Host = host
		do()
		return host(remote, hosts, secrets)
	}
}

// atTheWrite calls do once, as the next run looks at the clock for its record,
// right before its first write: all it sets up is there.
func (s *scratch) atTheWrite(do func()) {
	versions, asked := s.driver.Versions, false
	s.driver.Versions = func(ctx context.Context) map[string]string { asked = true; return versions(ctx) }
	s.driver.now = func() time.Time {
		if asked {
			asked, s.driver.Versions, s.driver.now = false, versions, nil
			do()
		}
		return time.Now()
	}
}

// meanwhileGate is the gate, with something done as it starts to judge.
type meanwhileGate struct{ meanwhile func() }

func (g meanwhileGate) Run(ctx context.Context, spec gate.Spec) (gate.Report, error) {
	g.meanwhile()
	return (&gate.Gate{}).Run(ctx, spec)
}

// another is a second driver of s, as another process of the machine is, with
// a session of its own that does work.
func (s *scratch) another(work func(runner.RunSpec)) (*Driver, *fakeSession) {
	session := &fakeSession{t: s.t, work: work}
	other := *s.driver
	other.Launcher, other.Gate = session, &gate.Gate{}
	return &other, session
}

// markedForWeb files a ticket of api's that web shadows, and runs its real run
// to its pull request, committing file.
func (s *scratch) markedForWeb(file string) *ticket.Ticket {
	s.t.Helper()
	tk, err := s.svc.Create(s.t.Context(), ticket.Ticket{To: "api", Title: "Add " + file, Body: goodBody, Level: 2, Shadow: "web"})
	if err != nil {
		s.t.Fatal(err)
	}
	s.session.work = func(spec runner.RunSpec) { builderCommit(s.t, spec, file, "real\n") }
	s.set(tk.ID, func(x *ticket.Ticket) { x.HoldsLane = true }) // or one still in review would refuse it
	if res, err := s.driver.Run(s.t.Context(), tk.ID); err != nil || res.Status != ticket.StatusInReview {
		s.t.Fatalf("the real run: %+v, %v", res, err)
	}
	return s.read(tk.ID)
}

// Two shadows of one Builder on two tickets: the second runs from its start to
// its end while the first is in its session, or in its gate, by when the
// first's branch is at origin and its record alone would have its clone
// removed. The first keeps its clone, nothing said of it, and both end done
// with their branches at origin and their clones and lock files gone. A clone
// of a run of theirs that has ended goes, the locks saying nothing of it.
func TestARunThatGoesKeepsItsCloneFromItsBuildersOtherRuns(t *testing.T) {
	was := slog.Default()
	t.Cleanup(func() { slog.SetDefault(was) })
	for _, during := range []string{"session", "gate"} {
		var logged bytes.Buffer
		slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
		s := newScratch(t, nil)
		s.onOneRepository()
		one, two := s.markedForWeb("one.txt"), s.markedForWeb("two.txt")
		var warned []string
		s.driver.Warn = func(format string, args ...any) { warned = append(warned, format) }
		var clone string
		meanwhile := func() {
			locks, err := RunLocks(s.p, "proj")
			if err != nil || len(locks) != 1 || locks[0].Builder != "web" {
				t.Fatalf("%s: the first shadow's own lock: %+v, %v", during, locks, err)
			}
			if clone = s.p.RunClone("proj", "web", locks[0].RunID); !isDir(clone) {
				t.Fatalf("%s: the first shadow has no clone at %s", during, clone)
			}
			other, session := s.another(func(spec runner.RunSpec) {
				if !isDir(clone) {
					t.Errorf("%s: the second shadow's start removed the first's clone", during)
				}
				builderCommit(t, spec, "two.txt", "shadow\n")
			})
			if res, err := other.Shadow(t.Context(), two.ID, "web"); err != nil || res.Status != ticket.StatusDone || session.launched != 1 {
				t.Errorf("%s: the second shadow: %+v, %v", during, res, err)
			}
			if !isDir(clone) {
				t.Errorf("%s: the second shadow left the first without its clone", during)
			}
		}
		s.session.work = func(spec runner.RunSpec) {
			builderCommit(t, spec, "one.txt", "shadow\n")
			if during == "session" {
				meanwhile()
			}
		}
		if during == "gate" {
			s.driver.Gate = meanwhileGate{meanwhile}
		}
		res, err := s.driver.Shadow(t.Context(), one.ID, "web")
		if err != nil || res.Status != ticket.StatusDone {
			t.Errorf("%s: the first shadow: %+v, %v", during, res, err)
		}
		if clone == "" || isDir(clone) {
			t.Errorf("%s: the first shadow's clone %q after its end", during, clone)
		}
		for _, tk := range []*ticket.Ticket{one, two} {
			if !s.onRemote("shadow/web/" + tk.ID) {
				t.Errorf("%s: origin holds no branch of the shadow of %s", during, tk.ID)
			}
		}
		if locks, err := RunLocks(s.p, "proj"); err != nil || len(locks) != 0 {
			t.Errorf("%s: lock files of runs that have ended: %+v, %v", during, locks, err)
		}
		if strings.Contains(logged.String(), "clone") || len(warned) != 0 {
			t.Errorf("%s: a clone was warned of: %q\n%s", during, warned, logged.String())
		}
	}
}

// A shadow holds both its locks until the copy it leaves for the reads of its
// commit is made.
func TestAShadowHoldsItsLocksUntilItsCopyIsMade(t *testing.T) {
	s := newScratch(t, nil)
	s.withPulls("")
	tk, _ := s.shadowed()
	dir := s.p.ShadowPullsOf("proj", tk.ID)
	copying, free := 0, 0
	t.Cleanup(func() { vcs.Observe = nil })
	vcs.Observe = func(cmd *exec.Cmd) {
		if !slices.ContainsFunc(cmd.Args, func(arg string) bool { return strings.HasPrefix(arg, dir) }) {
			return
		}
		copying++
		look := LookAtLock(s.p.TicketShadowLock("proj", tk.ID))
		listed, err := RunLocks(s.p, "proj")
		if look.State != locks.Held || look.Err != nil || err != nil || len(listed) != 1 || RunGoes(s.p, "proj", "web", listed[0].RunID).State != locks.Held {
			free++
		}
	}
	s.shadowWork()
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	vcs.Observe = nil
	if err != nil || res.Status != ticket.StatusDone || copying == 0 || free != 0 {
		t.Errorf("the shadow: %+v, %v; of %d git calls of its copy, %d ran without its locks", res, err, copying, free)
	}
}

// While a run of a ticket goes, by hand or not, a gate-again of the ticket and
// a second run of it are refused by the ticket's lock, though a person set the
// ticket failed, or set it ready and addressed it to another Builder of the
// repository; nothing of theirs is recorded, and the run that goes is named.
func TestATicketWhoseRunGoesGetsNoSecondRun(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name  string
		moved func(x *ticket.Ticket)
		again bool
	}{
		{"a gate-again", func(x *ticket.Ticket) { x.Status = ticket.StatusFailed }, true},
		{"a run of another Builder", func(x *ticket.Ticket) { x.Status, x.To = ticket.StatusReady, "web" }, false},
	} {
		s := newScratch(t, nil)
		s.onOneRepository()
		tk := s.ticket(goodBody)
		other, session := s.another(nil)
		s.session.work = func(spec runner.RunSpec) {
			s.set(tk.ID, row.moved)
			unchanged := s.asItWas(tk.ID)
			res, err := other.Start(t.Context(), tk.ID, row.again, "")
			refusedNotNow(t, row.name, err, CodeTicketRunGoing)
			if err != nil && !strings.Contains(err.Error(), "run "+spec.RunID+", process ") {
				t.Errorf("%s: the refusal names no run that goes: %v", row.name, err)
			}
			unchanged(row.name, res)
			if session.launched != 0 {
				t.Errorf("%s: the refused run started a session", row.name)
			}
			goodWork(t)(spec)
		}
		if _, err := s.driver.Run(t.Context(), tk.ID); s.session.launched != 1 {
			t.Fatalf("%s: the run that goes started no session: %v", row.name, err)
		}
	}
}

// formRow is a form of a run, as the flags of the command name it, with its
// Builder, the status it ends at, and what readies a ticket for it.
type formRow struct {
	name, builder string
	again         bool
	ends          string
	ready         func(t *testing.T) (*scratch, *ticket.Ticket)
}

func (r formRow) shadow() string {
	if r.builder == "web" {
		return "web"
	}
	return ""
}

func (r formRow) start(t *testing.T, d *Driver, id string) (Result, error) {
	return d.Start(t.Context(), id, r.again, r.shadow())
}

func formRows() []formRow {
	return []formRow{
		{"a new run", "api", false, ticket.StatusInReview, func(t *testing.T) (*scratch, *ticket.Ticket) {
			s := newScratch(t, nil)
			return s, s.ticket(goodBody)
		}},
		{"a round", "api", false, ticket.StatusInReview, func(t *testing.T) (*scratch, *ticket.Ticket) {
			s, tk, _ := failedAtTheGate(t)
			s.setLimit(tk.ID, 10)
			s.ready(tk.ID)
			s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "round.txt", "round\n") }
			return s, tk
		}},
		{"a gate-again", "api", true, ticket.StatusInReview, func(t *testing.T) (*scratch, *ticket.Ticket) {
			s, tk, _ := failedAtTheGate(t)
			s.setLimit(tk.ID, 10)
			return s, tk
		}},
		{"a shadow", "web", false, ticket.StatusDone, func(t *testing.T) (*scratch, *ticket.Ticket) {
			s := newScratch(t, nil)
			tk, _ := s.shadowed()
			return s, tk
		}},
		{"a shadow's gate-again", "web", true, ticket.StatusDone, func(t *testing.T) (*scratch, *ticket.Ticket) {
			s := newScratch(t, nil)
			tk, _ := s.shadowed()
			s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
				r := goodResult(spec)
				r.Failed, r.Outcome = true, "error_max_turns"
				return r, nil
			}
			if res, err := s.driver.Shadow(t.Context(), tk.ID, "web"); res.Status != ticket.StatusBlocked {
				t.Fatalf("the capped shadow: %+v, %v", res, err)
			}
			if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueGateAgain, ""); err != nil {
				t.Fatal(err)
			}
			return s, tk
		}},
	}
}

// Each form of a run is refused, exit 75, while another run of its ticket goes
// on the machine, a shadow's while the ticket's shadow does, and while a run of
// its Builder that an older saasy started does; the ticket stays as it was.
func TestEachFormOfARunIsRefusedForARunThatGoesHere(t *testing.T) {
	t.Parallel()
	const going = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e60"
	for _, row := range formRows() {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			s, tk := row.ready(t)
			unchanged, code := s.asItWas(tk.ID), CodeTicketRunGoing
			if row.shadow() != "" {
				code = CodeShadowRunning
			}
			release, err := acquireTicketLock(s.p, "proj", tk.ID, going, row.shadow() != "")
			if err != nil {
				t.Fatal(err)
			}
			res, err := row.start(t, s.driver, tk.ID)
			refusedNotNow(t, "another run of the ticket", err, code)
			unchanged("another run of the ticket", res)
			release()
			holdBuilderLock(t, s.p, row.builder, going)
			res, err = row.start(t, s.driver, tk.ID)
			refusedNotNow(t, "an older saasy's run of the Builder", err, CodeOlderSaasyRunGoing)
			unchanged("an older saasy's run of the Builder", res)
		})
	}
}

// A run whose Builder is paused, or, for one that the daemon started, its
// project, right before its first write, all that it sets up there, claims
// nothing, writes nothing, and leaves no clone, exit 75 under the pause's code;
// and the same run started once the pause is lifted ends as it would have.
func TestARunSettingUpWhenThePauseComesClaimsNothing(t *testing.T) {
	t.Parallel()
	for _, row := range formRows() {
		for _, project := range []bool{false, true} {
			name := row.name + ", its Builder paused"
			if project {
				name = row.name + ", its project paused"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				s, tk := row.ready(t)
				code := CodeBuilderPaused
				lift := func() error { _, err := ClearPause(s.p, "proj", row.builder); return err }
				set := func() error {
					return SetPause(s.p, "proj", Pause{Builder: row.builder, Reason: "by hand in the repo", By: "mayor"})
				}
				if project {
					code, s.driver.Unattended = CodeProjectPaused, true
					set = func() error { _, err := s.svc.Pause(t.Context(), "away"); return err }
					lift = func() error { _, err := s.svc.Unpause(t.Context()); return err }
				}
				clones, unchanged := -1, s.asItWas(tk.ID)
				s.atTheWrite(func() {
					clones = len(s.unrecorded())
					if err := set(); err != nil {
						t.Error(err)
					}
				})
				res, err := row.start(t, s.driver, tk.ID)
				refusedNotNow(t, "the run", err, code)
				if want := map[bool]int{false: 1, true: 0}[row.again]; clones != want {
					t.Fatalf("the pause came with %d clones of the run there, want %d", clones, want)
				}
				if err != nil && strings.Contains(err.Error(), "could not be written") {
					t.Errorf("the pause is said as a record that could not be written: %v", err)
				}
				unchanged("the run", res)
				if left := s.unrecorded(); len(left) != 0 {
					t.Errorf("a clone of the refused run is left: %v", left)
				}
				if locks, err := RunLocks(s.p, "proj"); err != nil || len(locks) != 0 {
					t.Errorf("the refused run left its lock file: %+v, %v", locks, err)
				}
				if err := lift(); err != nil {
					t.Fatal(err)
				}
				if res, err := row.start(t, s.driver, tk.ID); err != nil || res.Status != row.ends {
					t.Errorf("the run once the pause is lifted: %+v, %v; want it %s", res, err, row.ends)
				}
			})
		}
	}
}

// A run that finds the pause at its start is refused the same way with nothing
// set up, its code host not asked and no folder of its own made, for each form
// of a run; and one that a person starts goes on under the project's pause.
func TestARunRefusedForAPauseAtItsStartExitsSeventyFive(t *testing.T) {
	t.Parallel()
	for _, row := range formRows() {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			s, tk := row.ready(t)
			unchanged, folders, host, asked := s.asItWas(tk.ID), s.runFolders(), s.driver.Host, false
			s.atTheHost(func() { asked = true })
			if err := SetPause(s.p, "proj", Pause{Builder: row.builder, Reason: "by hand in the repo", By: "mayor"}); err != nil {
				t.Fatal(err)
			}
			res, err := row.start(t, s.driver, tk.ID)
			refusedNotNow(t, "its Builder paused", err, CodeBuilderPaused)
			unchanged("its Builder paused", res)
			if _, err := ClearPause(s.p, "proj", row.builder); err != nil {
				t.Fatal(err)
			}
			if _, err := s.svc.Pause(t.Context(), "away"); err != nil {
				t.Fatal(err)
			}
			s.driver.Unattended = true
			res, err = row.start(t, s.driver, tk.ID)
			refusedNotNow(t, "its project paused", err, CodeProjectPaused)
			unchanged("its project paused", res)
			if asked || s.runFolders() != folders {
				t.Errorf("a run refused at its start set something up: its host asked %v, %d run folders, was %d", asked, s.runFolders(), folders)
			}
			s.driver.Unattended, s.driver.Host = false, host
			if res, err := row.start(t, s.driver, tk.ID); err != nil || res.Status != row.ends {
				t.Errorf("a run by hand under the project's pause: %+v, %v", res, err)
			}
		})
	}
}

// A pause that comes after a run's start refuses the write the run would make
// in its claim's place too: the hold for the Chief's approval, the limit on a
// round's runs, and the settled pull request. Once it is lifted the write is
// made.
func TestAPauseRefusesTheWriteInAClaimsPlace(t *testing.T) {
	t.Parallel()
	set := func(change func(*ticket.Ticket)) func(t *testing.T, s *scratch) *ticket.Ticket {
		return func(t *testing.T, s *scratch) *ticket.Ticket {
			tk := s.ticket(goodBody)
			s.set(tk.ID, change)
			return tk
		}
	}
	for _, row := range []struct {
		name  string
		ready func(t *testing.T, s *scratch) *ticket.Ticket
		wrote func(res Result) bool
	}{
		{"the hold for the approval", set(func(x *ticket.Ticket) { x.Rounds = 3 }), func(res Result) bool { return res.Waits }},
		{"the limit on the round's runs", set(func(x *ticket.Ticket) { x.RoundRuns = 3 }), func(res Result) bool { return res.AtLimit }},
		{"the settled pull request", func(t *testing.T, s *scratch) *ticket.Ticket {
			tk, was := inReviewThenReady(t, s)
			s.session.work, s.session.result = s.settledIn(codehost.PullMerged, was.Branch, was.VerifiedCommit), vendorCut
			if _, err := s.driver.Run(t.Context(), tk.ID); err == nil || s.read(tk.ID).Status != ticket.StatusReady {
				t.Fatalf("the round that is cut: %v", err)
			}
			s.session.result = nil
			return tk
		}, func(res Result) bool { return res.Settled }},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			s := roundScratch(t, nil, "")
			tk := row.ready(t, s)
			unchanged := s.asItWas(tk.ID)
			s.atTheHost(func() {
				if err := SetPause(s.p, "proj", Pause{Builder: "api", By: "mayor"}); err != nil {
					t.Error(err)
				}
			})
			res, err := s.driver.Start(t.Context(), tk.ID, false, "")
			refusedNotNow(t, "the write", err, CodeBuilderPaused)
			unchanged("the write", res)
			if _, err := ClearPause(s.p, "proj", "api"); err != nil {
				t.Fatal(err)
			}
			if res, err := s.driver.Start(t.Context(), tk.ID, false, ""); !row.wrote(res) || len(s.unrecorded()) != 0 {
				t.Errorf("once the pause is lifted: %+v, %v", res, err)
			}
		})
	}
}

// A shadow that cannot start writes a held record in its place, but none while
// its Builder is paused: refused for a pause that came after its start, it
// leaves no record and no run folder, and is held once the pause is lifted.
func TestAShadowThatCannotStartIsNotHeldUnderAPause(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	pause := func() error { return SetPause(s.p, "proj", Pause{Builder: "web", By: "mayor"}) }
	s.driver.Host = func(string, map[string]config.Host, Secrets) (codehost.Host, codehost.Repo, error) {
		if err := pause(); err != nil {
			t.Error(err)
		}
		return nil, codehost.Repo{}, errors.New("no host answers")
	}
	unchanged, runs, folders := s.asItWas(tk.ID), len(s.runs()), s.runFolders()
	res, err := s.driver.Start(t.Context(), tk.ID, false, "web")
	refusedNotNow(t, "a shadow that cannot start, its Builder paused", err, CodeBuilderPaused)
	unchanged("a shadow that cannot start, its Builder paused", res)
	if res.Held != nil || s.runFolders() != folders {
		t.Errorf("the refused shadow left something: %+v; %d run folders, was %d", res, s.runFolders(), folders)
	}
	if _, err := ClearPause(s.p, "proj", "web"); err != nil {
		t.Fatal(err)
	}
	pause = func() error { return nil }
	if res, _ := s.driver.Shadow(t.Context(), tk.ID, "web"); res.RunID == "" || res.Held == nil || res.Held.Why != ticket.HeldRefused || len(s.runs()) != runs+1 {
		t.Errorf("the shadow once the pause is lifted: %+v; %d records, was %d", res, len(s.runs()), runs)
	}
}

// A gate-again takes up a ticket whose run was killed at verifying, though the
// dead run's two lock files stand, each naming it; and the older run's own
// file is left for a daemon.
func TestTheLockFilesOfADeadRunHoldNoGateAgainBack(t *testing.T) {
	t.Parallel()
	s, tk, first := failedAtTheGate(t)
	s.setLimit(tk.ID, 10)
	rewriteKept(t, s, first.RunID, func(r *ticket.RunRecord) { r.Status, r.Failure, r.EndedAt = ticket.StatusVerifying, nil, nil })
	s.set(tk.ID, func(x *ticket.Ticket) { x.Status = ticket.StatusVerifying })
	for _, path := range []string{s.p.TicketLock("proj", tk.ID), s.p.RunLock("proj", "api", first.RunID)} {
		if err := os.WriteFile(path, []byte(LockLine(first.RunID, 4242, s.record(first.RunID).StartedAt)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil || res.Status != ticket.StatusInReview || res.Continues != first.RunID {
		t.Errorf("GateAgain: %+v, %v", res, err)
	}
	if !isFile(t, s.p.RunLock("proj", "api", first.RunID)) {
		t.Error("the gate-again removed the dead run's own lock file")
	}
}
