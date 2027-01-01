//go:build integration

package ticket

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// goingRun is a run that goes on machine here, its claim at origin and the start
// of a wait on rec alone, and another machine's clone.
type goingRun struct {
	t           *testing.T
	remote      string
	here, other *Service
	rec         *RunRecord
}

func newGoingRun(t *testing.T) goingRun {
	t.Helper()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	other := heldService(t, remote, "host-b", new([]string))
	tk := mustCreate(t, other, Ticket{Title: "going"})
	here := heldService(t, remote, "host-a", new([]string))
	refresh(t, here)
	w := goingRun{t, remote, here, other, claimRecord(here, thisRun, tk)}
	w.move(StatusReady, StatusClaimed)
	w.rec.CIWaits = []CIWait{{From: here.now()}}
	return w
}

func (w goingRun) move(from, to string) {
	w.t.Helper()
	_, err := w.here.As(config.ActorSaasy, thisRun).Transition(context.Background(), w.rec.Ticket, []string{from}, to, "", w.rec)
	must(w.t, err)
}

// try is a try to bring the record to origin, and the step it failed at, or -1.
func (w goingRun) try() (OriginStep, error) {
	err := w.here.WriteRunToOrigin(context.Background(), w.rec)
	if failed := new(NotAtOriginError); errors.As(err, &failed) {
		return failed.Step, err
	}
	return -1, err
}

// waits is how many waits the run's record has as svc pulls it, and whether it
// says that the run has ended.
func (w goingRun) waits(svc *Service) (int, bool) {
	w.t.Helper()
	refresh(w.t, svc)
	rec, err := svc.Store.ReadRun(thisRun)
	must(w.t, err)
	return len(rec.CIWaits), rec.EndedAt != nil
}

// hook has every push to origin run script first, until mend.
func (w goingRun) hook(script string) (mend func() error) {
	hook := filepath.Join(w.remote, "hooks", "pre-receive")
	must(w.t, errors.Join(os.MkdirAll(filepath.Dir(hook), 0o755), os.WriteFile(hook, []byte("#!/bin/sh\n"+script+"\n"), 0o755)))
	return func() error { return os.Remove(hook) }
}

// A try whose record is not known to be at origin says the step it failed at and
// each failure, and the next brings there what is missing. It runs alone: git's
// calls are seen through vcs.Observe, and one row shortens a try's bound.
func TestATryIsDoneOnlyWhereItsRecordIsKnownToBeAtOrigin(t *testing.T) {
	bound := sayWrite
	t.Cleanup(func() { vcs.Observe, sayWrite = nil, bound })
	for name, c := range map[string]struct {
		breaks    func(w goingRun) (mend func() error)
		step      OriginStep
		says      []string
		committed int
	}{
		"a count that cannot be read after the commit": {func(w goingRun) func() error {
			head, committed := filepath.Join(w.here.Store.Dir, ".git", "HEAD"), false
			vcs.Observe = func(cmd *exec.Cmd) {
				committed = committed || slices.Contains(cmd.Args, "commit")
				if committed && slices.Contains(cmd.Args, "refs/remotes/origin/main") {
					vcs.Observe = nil
					must(t, os.Rename(head, head+".away"))
				}
			}
			return func() error { return os.Rename(head+".away", head) }
		}, StepCount, []string{"not known to be at origin"}, 1},
		"a push refused after a pull that went through": {func(w goingRun) func() error { return w.hook("exit 1") }, StepPush, []string{"git push"}, 1},
		"a pull and a write that both fail": {func(w goingRun) func() error {
			file := w.here.Store.RunPath(thisRun)
			must(t, errors.Join(os.Rename(w.remote, w.remote+".away"), os.Rename(file, file+".away"), os.Mkdir(file, 0o755)))
			return func() error {
				return errors.Join(os.Rename(w.remote+".away", w.remote), os.Remove(file), os.Rename(file+".away", file))
			}
		}, StepPull, []string{"git fetch", "reading whether the run has ended", "is a directory"}, 0},
		"a pull that hangs": {func(goingRun) func() error {
			sayWrite = 12 * time.Second
			vcs.Observe = func(cmd *exec.Cmd) {
				if slices.Contains(cmd.Args, "fetch") {
					time.Sleep(sayWrite * 3 / 4)
				}
			}
			return func() error { vcs.Observe, sayWrite = nil, bound; return nil }
		}, StepPull, []string{"git fetch", "deadline exceeded"}, 1},
	} {
		w := newGoingRun(t)
		mend := c.breaks(w)
		step, err := w.try()
		must(t, mend())
		if step != c.step || errors.As(err, new(*RunEndedError)) {
			t.Fatalf("%s: failed at step %d, want %d: %v", name, step, c.step, err)
		}
		testutil.SaysEach(t, name, err.Error(), c.says...)
		here, err := w.here.Store.ReadRun(thisRun)
		if status := testutil.GitOut(t, w.here.Store.Dir, "status", "--porcelain"); err != nil || status != "" || len(here.CIWaits) != c.committed {
			t.Errorf("%s: the record here %+v, %v; not committed %q", name, here, err, status)
		}
		before, _ := w.waits(w.other)
		_, err = w.try()
		if after, _ := w.waits(w.other); err != nil || before != 0 || after != 1 {
			t.Errorf("%s: origin had %d waits, and %d after the next try, %v", name, before, after, err)
		}
	}
}

// A try whose push hangs ends inside another write's wait for the records, so
// that a run's move beside it is not refused, and carries to origin what the try
// had committed. By the defaults, the end of a git that was stopped among it, a
// try holds the records for less than that wait.
func TestATryWhosePushHangsLetsARunsMoveHaveTheRecords(t *testing.T) {
	if sayWrite+vcs.CleanupBound >= lockWait*3/4 {
		t.Fatalf("a try's bound %s and vcs's cleanup %s against the records lock's wait %s", sayWrite, vcs.CleanupBound, lockWait)
	}
	write, wait := sayWrite, lockWait
	t.Cleanup(func() { sayWrite, lockWait = write, wait })
	sayWrite, lockWait = 8*time.Second, 45*time.Second
	w := newGoingRun(t)
	hung := filepath.Join(w.remote, "hung")
	// It hangs past the try's bound, and no longer than the test needs.
	w.hook("[ -e " + hung + " ] && exit 0\ntouch " + hung + "\nexec sleep 9")
	tried := make(chan OriginStep, 1)
	go func() {
		step, _ := w.try()
		tried <- step
	}()
	for _, err := os.Stat(hung); err != nil && len(tried) == 0; _, err = os.Stat(hung) {
		time.Sleep(10 * time.Millisecond)
	}
	w.move(StatusClaimed, StatusInProgress)
	if step := <-tried; step != StepPush {
		t.Errorf("a try whose push hung ended at step %d, want %d", step, StepPush)
	}
	if n, _ := w.waits(w.other); n != 1 {
		t.Error("the run's move did not carry the wait to origin")
	}
}

// Where another machine has written meanwhile that the run has ended, neither the
// start of a wait nor its end is written over that, whether the pull brings that
// record cleanly or by a merge with a start committed here. In any other merge of
// a run's record this side's stays.
func TestNoWaitIsWrittenOverARunThatAnotherMachineEnded(t *testing.T) {
	t.Parallel()
	for name, merged := range map[string]bool{"brought cleanly": false, "brought by a merge": true} {
		w := newGoingRun(t)
		if merged {
			mend := w.hook("exit 1")
			if step, err := w.try(); step != StepPush {
				t.Fatalf("%s: the start that was to stay here: %v", name, err)
			}
			must(t, mend())
		}
		w.waits(w.other)
		ended, err := w.other.Store.ReadRun(thisRun)
		must(t, err)
		going, _ := Encode(ended)
		at := w.other.now()
		ended.EndedAt, ended.Status, ended.Failure = &at, StatusFailed, &RunFailure{Stage: "run", Reason: "its machine was not heard of"}
		must(t, w.other.WriteRun(t.Context(), ended))
		if _, err := w.try(); !errors.As(err, new(*RunEndedError)) {
			t.Errorf("%s: the try: %v", name, err)
		}
		if err := w.here.WriteGoingRun(t.Context(), w.rec); !errors.As(err, new(*RunEndedError)) {
			t.Errorf("%s: the write of the wait's end: %v", name, err)
		}
		for _, svc := range []*Service{w.here, w.other} {
			if n, over := w.waits(svc); n != 0 || !over {
				t.Errorf("%s: a clone has %d waits, the run ended %v", name, n, over)
			}
		}
		over, _ := Encode(ended)
		for i, sides := range [][2][]byte{{over, over}, {going, going}, {over, going}, {nil, over}, {going, nil}, {[]byte("{"), over}, {going, []byte("{")}} {
			if got, _, err := w.here.keepRemoteOnConflict("runs/"+thisRun+".json", sides[0], sides[1]); got != nil || err != nil {
				t.Errorf("merge %d does not keep this side's: %s, %v", i, got, err)
			}
		}
	}
}
