//go:build integration

package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// movedTwice is a round of s whose claim is refused as moved, its ticket read
// again; again, where it is set, moves the ticket once more before the second
// claim.
func movedTwice(t *testing.T, s *scratch, again func(id string)) *ticket.Ticket {
	t.Helper()
	tk, _, was := gateFailed(t, s, threeLines(t))
	s.set(tk.ID, func(x *ticket.Ticket) { x.Status, x.Rounds, x.ReturnedBy = ticket.StatusReady, 2, was.RunID })
	s.driver.Versions = func(context.Context) map[string]string {
		s.driver.Versions = nil
		s.ready(tk.ID)
		return nil
	}
	continuing := 0
	s.driver.Say = func(format string, args ...any) {
		if strings.Contains(fmt.Sprintf(format, args...), ": continuing ") {
			if continuing++; continuing == 2 && again != nil {
				again(tk.ID)
			}
		}
	}
	s.driver.newID = func() (string, error) { return roundRunID, nil }
	return tk
}

// A round's claim refused as moved, and moved again before its second claim,
// is refused: nothing claimed or recorded, the clone removed, no session.
func TestARoundMovedTwiceStartsNothing(t *testing.T) {
	t.Parallel()
	s := roundScratch(t, nil, "")
	tk := movedTwice(t, s, func(id string) { s.set(id, func(x *ticket.Ticket) { x.Rounds = 5 }) })
	runs := len(s.runs())
	res, err := s.driver.Run(s.ctx, tk.ID)
	if err == nil || !strings.Contains(err.Error(), "a second time, so this run starts nothing on it: start it again") || res.Status != "" {
		t.Fatalf("want a refusal: %+v, %v", res, err)
	}
	if got := s.read(tk.ID); got.Status != ticket.StatusReady || len(s.runs()) != runs || s.session.launched != 1 || isDir(s.p.RunClone("proj", "api", roundRunID)) {
		t.Errorf("the ticket at %s, %d runs (was %d), %d sessions, the clone there %v", got.Status, len(s.runs()), runs, s.session.launched, isDir(s.p.RunClone("proj", "api", roundRunID)))
	}
}

// A round whose claim moved once makes its clone once, and its second claim
// runs its session in that clone.
func TestARoundMovedOnceMakesItsCloneOnce(t *testing.T) {
	s := roundScratch(t, nil, "")
	tk := movedTwice(t, s, nil)
	var clones []string
	t.Cleanup(func() { vcs.Observe = nil })
	vcs.Observe = func(cmd *exec.Cmd) {
		if slices.Contains(cmd.Args, "clone") && slices.Contains(cmd.Args, "--branch") {
			clones = append(clones, strings.Join(cmd.Args, " "))
		}
	}
	s.session.work = goodWork(t)
	res, err := s.driver.Run(t.Context(), tk.ID)
	vcs.Observe = nil
	if err != nil || res.Status != ticket.StatusInReview || len(clones) != 1 || s.session.spec.Clone != s.p.RunClone("proj", "api", roundRunID) {
		t.Errorf("%+v, %v; the clones made %q, the session in %s", res, err, clones, s.session.spec.Clone)
	}
}

// brokerWrote writes the level and the statements report the broker would, as
// written.
func brokerWrote(t *testing.T, spec runner.RunSpec, level, statements string) {
	t.Helper()
	for name, text := range map[string]string{"level.json": level, "statements.json": statements} {
		if text != "" {
			if err := os.WriteFile(filepath.Join(spec.RunDir, "bridge", name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A swapped model, processes left, and a sweep not done each get one warning,
// and the run still ends in_review; a level of 0 or 6 is warned and not
// recorded, 1 and 5 recorded, and a statements report that cannot be read is
// warned and refuses nothing.
func TestASessionsWarningsRefuseNothing(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	for _, c := range []struct {
		level, recorded int
		statements      string
	}{{0, 0, "{"}, {6, 0, ""}, {1, 1, ""}, {5, 5, ""}} {
		tk := s.ticket(goodBody)
		s.session.work = func(spec runner.RunSpec) {
			goodWork(t)(spec)
			brokerWrote(t, spec, fmt.Sprintf(`{"level":%d}`, c.level), c.statements)
		}
		s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
			r := goodResult(spec)
			r.ModelSubstituted, r.Model, r.Leftover, r.Unswept = true, "claude-haiku-4-5", 2, "the sweep was refused"
			return r, nil
		}
		res, err := s.driver.Run(t.Context(), tk.ID)
		count := func(part string) int {
			return len(slices.DeleteFunc(slices.Clone(res.Warnings), func(w string) bool { return !strings.Contains(w, part) }))
		}
		levels, statements := count("level the Builder reported"), count("statements the Builder reported")
		if err != nil || res.Status != ticket.StatusInReview || count("not on") != 1 || count("left 2 process") != 1 || count("was not stopped") != 1 ||
			(levels == 1) != (c.recorded == 0) || (statements == 1) != (c.statements != "") || s.record(res.RunID).PRLevel != c.recorded {
			t.Errorf("a level of %d: %+v, %v; recorded %d", c.level, res, err, s.record(res.RunID).PRLevel)
		}
		s.landed(tk.ID)
	}
}

// A session that ran, its launch still an error, has its level and its
// statements report on the record.
func TestALaunchErrorAfterASessionKeepsItsReports(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.session.work = func(spec runner.RunSpec) {
		goodWork(t)(spec)
		brokerWrote(t, spec, `{"level":3}`, `{"items":[{"id":"EXA-1","tests":["internal/run TestALaunchErrorAfterASessionKeepsItsReports"]}]}`)
	}
	s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
		return goodResult(spec), errors.New("the launch failed once its session had run")
	}
	res, err := s.driver.Run(t.Context(), tk.ID)
	if rec := s.record(res.RunID); err == nil || rec.PRLevel != 3 || len(rec.Statements) != 1 || rec.Statements[0].ID != "EXA-1" {
		t.Errorf("%v; the record's level %d and statements %+v", err, rec.PRLevel, rec.Statements)
	}
}

// Before the gate, a pull request open on a head in a fork or on another
// branch, or a first ask the host does not answer, fails the run at
// pull-request: no gate, nothing opened.
func TestAPullRequestNotHeldBeforeTheGateFailsTheRun(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		pull func(branch string) *codehost.PullState
		ask  error
		says string
	}{
		"a head in a fork": {func(branch string) *codehost.PullState {
			return &codehost.PullState{Number: 7, State: codehost.PullOpen, HeadBranch: branch, HeadRepo: "someone/api", HeadRepoID: 2, BaseRepoID: 1}
		}, nil, ""},
		"a head on another branch": {func(string) *codehost.PullState { return openOn("another") }, nil, ""},
		"no answer":                {nil, errors.New("GitHub answered 502"), "--gate-again"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			tk := s.ticket(goodBody)
			branch, err := vcs.BranchName(tk.To, tk.ID, tk.Title)
			if err != nil {
				t.Fatal(err)
			}
			if c.pull != nil {
				s.host.pull = c.pull(branch)
			}
			s.host.listErr = c.ask
			gated := 0
			s.driver.Gate = gateThen{s.driver.Gate, func() { gated++ }}
			res, err := s.driver.Run(t.Context(), tk.ID)
			if err == nil || res.Failure == nil || res.Failure.Stage != StagePR || gated != 0 || len(s.host.opened) != 0 || !strings.Contains(res.Failure.Reason, c.says) {
				t.Errorf("%+v, %v; gated %d, opened %d", res.Failure, err, gated, len(s.host.opened))
			}
		})
	}
}

// A gate-again goes ahead while another run holds the repository's checkout,
// and prefetches nothing.
func TestAGateAgainTakesNoCheckoutLockAndNoPrefetch(t *testing.T) {
	wait := checkoutWait
	t.Cleanup(func() { checkoutWait = wait })
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.host.openErr = errors.New("GitHub answered 502: Bad Gateway")
	if first, err := s.driver.Run(t.Context(), tk.ID); err == nil || first.Failure == nil || first.Failure.Stage != StagePR {
		t.Fatalf("the first run should fail at its pull request: %+v, %v", first, err)
	}
	s.host.openErr = nil
	repo, err := vcs.RepoName(s.remote)
	if err != nil {
		t.Fatal(err)
	}
	checkoutWait = 300 * time.Millisecond
	release, err := acquireCheckoutLock(t.Context(), s.p, "proj", repo, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e52", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var said []string
	s.driver.Say = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
	res, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil || res.Status != ticket.StatusInReview || slices.ContainsFunc(said, func(l string) bool { return strings.Contains(l, "prefetch") }) {
		t.Errorf("%+v, %v; said %q", res, err, said)
	}
}

// gateFirst is a gate that runs first, then judges as gate does.
type gateFirst struct {
	gate  Gater
	first func()
}

func (g gateFirst) Run(ctx context.Context, spec gate.Spec) (gate.Report, error) {
	g.first()
	return g.gate.Run(ctx, spec)
}

// The salvage's git, every git the run starts on its repository from the
// session to the gate (the collect, the search, and the push), starts in a
// process group of its own, and none before the session; this machine's copy
// of the record reads in_progress during the session, verifying at the gate,
// and in_review at the end.
func TestTheSalvagesGitIsInGroupsOfItsOwnAndTheCopyFollowsTheRun(t *testing.T) {
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	type started struct {
		args  string
		group bool
	}
	var gits []started
	sessionAt := -1
	t.Cleanup(func() { vcs.Observe = nil })
	ours := []string{s.p.Records("proj"), s.p.Studio("proj"), s.p.Charter("proj")}
	vcs.Observe = func(cmd *exec.Cmd) {
		at := slices.Index(cmd.Args, "-C")
		if at < 0 || slices.ContainsFunc(ours, func(dir string) bool { return strings.HasPrefix(cmd.Args[at+1], dir) }) {
			return
		}
		gits = append(gits, started{strings.Join(cmd.Args[at:], " "), cmd.SysProcAttr != nil && cmd.SysProcAttr.Setpgid})
	}
	var copies []string
	copyOf := func(runID string) {
		rec, err := kept(s.p, runID)
		if err != nil {
			t.Error(err)
			return
		}
		copies = append(copies, rec.Status)
	}
	runID := ""
	s.session.work = func(spec runner.RunSpec) {
		sessionAt, runID = len(gits), spec.RunID
		copyOf(runID)
		goodWork(t)(spec)
	}
	gateAt := -1
	s.driver.Gate = gateFirst{s.driver.Gate, func() { gateAt = len(gits); copyOf(runID) }}
	res, err := s.driver.Run(t.Context(), tk.ID)
	vcs.Observe = nil
	copyOf(runID)
	if err != nil || res.Status != ticket.StatusInReview || sessionAt <= 0 || gateAt <= sessionAt {
		t.Fatalf("%+v, %v; %d gits, %d before the session and %d before the gate", res, err, len(gits), sessionAt, gateAt)
	}
	for i, g := range gits[:gateAt] {
		if g.group != (i >= sessionAt) {
			t.Errorf("git %s, before the session %v, in a group of its own %v", g.args, i < sessionAt, g.group)
		}
	}
	if !slices.ContainsFunc(gits[sessionAt:gateAt], func(g started) bool { return strings.Contains(g.args, " push ") }) {
		t.Errorf("no push between the session and the gate: %v", gits[sessionAt:gateAt])
	}
	if !slices.Equal(copies, []string{ticket.StatusInProgress, ticket.StatusVerifying, ticket.StatusInReview}) {
		t.Errorf("this machine's copy read %q", copies)
	}
}

// A dead run's failure is written though its context was cancelled, under a
// records write's bound of 5 minutes: one shortened to nothing fails it.
func TestADeadRunsFailureIsWrittenWithinTheRecordsBound(t *testing.T) {
	was := recordTimeout
	t.Cleanup(func() { recordTimeout = was })
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	stopping, stop := context.WithCancel(t.Context())
	stop()
	var short, whole error
	var moved *ticket.Ticket
	s.session.work = func(spec runner.RunSpec) {
		copy, err := Kept(s.p, spec.RunID)
		if err != nil {
			t.Fatal(err)
		}
		recordTimeout = 0
		_, _, short = FailDead(stopping, s.svc, copy, "gone", time.Now())
		recordTimeout = was
		moved, _, whole = FailDead(stopping, s.svc, copy, "gone", time.Now())
	}
	_, _ = s.driver.Run(t.Context(), tk.ID)
	if was != 5*time.Minute || short == nil || whole != nil || moved == nil || moved.Status != ticket.StatusFailed {
		t.Errorf("the bound %s; with none left: %v; with a cancelled context: %v", was, short, whole)
	}
}
