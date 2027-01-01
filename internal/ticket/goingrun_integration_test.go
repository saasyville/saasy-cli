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

// try is a try to bring the record to origin, and the steps it failed at.
func (w goingRun) try() (steps []OriginStep, err error) {
	err = w.here.WriteRunToOrigin(context.Background(), w.rec)
	if got := new(NotAtOriginError); errors.As(err, &got) {
		for _, f := range got.Failed {
			steps = append(steps, f.Step)
		}
	}
	return steps, err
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

// A try whose record is not known to be at origin says each step it failed at and
// why, and which it did, and the next brings there what is missing. It runs alone:
// git's calls are seen through vcs.Observe, and one row shortens the pull's bound.
func TestATryIsDoneOnlyWhereItsRecordIsKnownToBeAtOrigin(t *testing.T) {
	bound := sayPull
	t.Cleanup(func() { vcs.Observe, sayPull = nil, bound })
	for name, c := range map[string]struct {
		breaks func(w goingRun) (mend func() error)
		failed []OriginStep
		last   OriginStep
		says   []string
		// written is how many waits the record here has after the try, and left
		// whether that is in no commit yet.
		written int
		left    bool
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
		}, []OriginStep{StepCount}, StepCount, []string{"not known to be at origin"}, 1, false},
		"a push refused after a pull that went through": {func(w goingRun) func() error { return w.hook("exit 1") }, []OriginStep{StepPush}, StepPush, []string{"git push"}, 1, false},
		"a pull and a write that both fail": {func(w goingRun) func() error {
			file := w.here.Store.RunPath(thisRun)
			must(t, errors.Join(os.Rename(w.remote, w.remote+".away"), os.Rename(file, file+".away"), os.Mkdir(file, 0o755)))
			return func() error {
				return errors.Join(os.Rename(w.remote+".away", w.remote), os.Remove(file), os.Rename(file+".away", file))
			}
		}, []OriginStep{StepPull, StepWrite}, StepWrite, []string{"git fetch", "reading whether the run has ended", "is a directory"}, 0, false},
		"a pull and a commit that both fail": {func(w goingRun) func() error {
			lock := filepath.Join(w.here.Store.Dir, ".git", "index.lock")
			must(t, errors.Join(os.Rename(w.remote, w.remote+".away"), os.WriteFile(lock, nil, 0o600)))
			return func() error { return errors.Join(os.Rename(w.remote+".away", w.remote), os.Remove(lock)) }
		}, []OriginStep{StepPull, StepCommit}, StepCommit, []string{"git fetch", "git add", "index.lock"}, 1, true},
		"a pull that hangs": {func(goingRun) func() error {
			// The try's own bound stays long, so that a machine that stalls still has
			// time for the commit.
			sayPull = 8 * time.Second
			vcs.Observe = func(cmd *exec.Cmd) {
				if slices.Contains(cmd.Args, "fetch") {
					time.Sleep(sayPull)
				}
			}
			return func() error { vcs.Observe, sayPull = nil, bound; return nil }
		}, []OriginStep{StepPull}, StepCommit, []string{"git fetch", "deadline exceeded"}, 1, false},
	} {
		w := newGoingRun(t)
		mend := c.breaks(w)
		failed, err := w.try()
		must(t, mend())
		got := new(NotAtOriginError)
		if !errors.As(err, &got) || !slices.Equal(failed, c.failed) || errors.As(err, new(*RunEndedError)) {
			t.Fatalf("%s: failed at the steps %d, want %d: %v", name, failed, c.failed, err)
		}
		for step := StepLock; step <= StepPush; step++ {
			if did := step <= c.last && !slices.Contains(c.failed, step); got.Did(step) != did {
				t.Errorf("%s: it says of step %d that it did it: %v", name, step, !did)
			}
		}
		testutil.SaysEach(t, name, err.Error(), c.says...)
		here, err := w.here.Store.ReadRun(thisRun)
		if status := testutil.GitOut(t, w.here.Store.Dir, "status", "--porcelain"); err != nil || (status != "") != c.left || len(here.CIWaits) != c.written {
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
	// Long enough that a machine that stalls for some seconds reaches the push.
	sayWrite, lockWait = 15*time.Second, 45*time.Second
	w := newGoingRun(t)
	hung := filepath.Join(w.remote, "it hung")
	// It hangs past the try's bound, and no longer than the test needs.
	w.hook("[ -e '" + hung + "' ] && exit 0\ntouch '" + hung + "'\nexec sleep 16")
	tried := make(chan []OriginStep, 1)
	go func() {
		failed, _ := w.try()
		tried <- failed
	}()
	for _, err := os.Stat(hung); err != nil; _, err = os.Stat(hung) {
		select {
		case failed := <-tried:
			t.Fatalf("the try ended at the steps %d, and its push never hung", failed)
		case <-time.After(10 * time.Millisecond):
		}
	}
	w.move(StatusClaimed, StatusInProgress)
	if failed := <-tried; !slices.Equal(failed, []OriginStep{StepPush}) {
		t.Errorf("a try whose push hung ended at the steps %d, want %d alone", failed, StepPush)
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
			if failed, err := w.try(); !slices.Equal(failed, []OriginStep{StepPush}) {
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
		to := w.here.now()
		w.rec.CIWaits[0].To = &to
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
