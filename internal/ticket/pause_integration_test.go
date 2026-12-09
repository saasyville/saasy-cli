//go:build integration

package ticket

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The project's pause across machines: written on one machine, committed as
// "pause: <reason>" and pushed, and seen through another clone of the same
// bare records remote; a second pause from the other machine keeps the first
// and names it; the lift there is committed as "unpause", pushed, and seen
// back on the first.
func TestAPauseIsPushedSeenOnAnotherMachineAndLifted(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnOther, warnHere []string
	other := heldService(t, remote, "host-b", &warnOther)
	refresh(t, other)
	mustCreate(t, other, Ticket{Title: "seed"})
	here := heldService(t, remote, "host-a", &warnHere)
	refresh(t, here)
	ctx := context.Background()

	pause, err := other.Pause(ctx, "the vendor is down")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := other.Repo.Unpushed(ctx); err != nil || n != 0 {
		t.Errorf("the pause is not pushed: %d unpushed, %v", n, err)
	}
	refresh(t, here)
	got, err := here.Store.ReadPause()
	if err != nil || !samePause(got, pause) || got.By != "tester" || got.Machine != "host-b" {
		t.Fatalf("the pause as this machine pulled it: %+v, %v", got, err)
	}
	if log := testutil.GitOut(t, here.Store.Dir, "log", "-1", "--format=%s", "--", PauseFile); log != "pause: the vendor is down" {
		t.Errorf("the pause's commit: %q", log)
	}

	_, err = here.Pause(ctx, "this machine's own reason")
	if err == nil || !strings.Contains(err.Error(), "already paused by tester@host-b") || !strings.Contains(err.Error(), "the vendor is down") {
		t.Errorf("a second pause on the other machine: %v", err)
	}
	if got, _ := here.Store.ReadPause(); got == nil || got.Machine != "host-b" {
		t.Errorf("the first pause was replaced: %+v", got)
	}

	was, err := here.Unpause(ctx)
	if err != nil || !samePause(was, pause) {
		t.Fatalf("unpause on this machine: %+v, %v", was, err)
	}
	refresh(t, other)
	if got, err := other.Store.ReadPause(); got != nil || err != nil {
		t.Errorf("the other machine still sees a pause after this machine lifted it: %+v, %v", got, err)
	}
	if log := testutil.GitOut(t, other.Store.Dir, "log", "-1", "--format=%an %s"); log != "tester unpause" {
		t.Errorf("the lift's commit: %q", log)
	}
	head := testutil.GitOut(t, other.Store.Dir, "rev-parse", "HEAD")
	if was, err := other.Unpause(ctx); was != nil || err != nil {
		t.Errorf("a second unpause: %+v, %v", was, err)
	}
	if got := testutil.GitOut(t, other.Store.Dir, "rev-parse", "HEAD"); got != head {
		t.Error("an unpause of a project not paused made a commit")
	}
	if len(warnOther)+len(warnHere) != 0 {
		t.Errorf("warnings: %v %v", warnOther, warnHere)
	}
}

// A pause or an unpause whose commit fails leaves the project as it was, the
// file with it, and commits nothing; once git can commit again, each goes
// through.
func TestAPauseWhoseCommitFailsLeavesTheProjectAsItWas(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnings []string
	svc := heldService(t, remote, "host-b", &warnings)
	refresh(t, svc)
	mustCreate(t, svc, Ticket{Title: "seed"})
	ctx := context.Background()
	lock := filepath.Join(svc.Store.Dir, ".git", "index.lock")
	stuck := func() {
		t.Helper()
		if err := os.WriteFile(lock, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	freed := func() {
		t.Helper()
		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
	}
	head := testutil.GitOut(t, svc.Store.Dir, "rev-parse", "HEAD")

	stuck()
	if _, err := svc.Pause(ctx, "held"); err == nil || !strings.Contains(err.Error(), "pause.json is as it was, and nothing was committed") {
		t.Errorf("a pause whose commit fails: %v", err)
	}
	if _, err := os.Lstat(svc.Store.PausePath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the pause's file was left behind: %v", err)
	}
	freed()
	if got := testutil.GitOut(t, svc.Store.Dir, "rev-parse", "HEAD"); got != head {
		t.Fatal("the failed pause moved the records")
	}
	pause, err := svc.Pause(ctx, "held")
	if err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(svc.Store.PausePath())
	if err != nil {
		t.Fatal(err)
	}

	head = testutil.GitOut(t, svc.Store.Dir, "rev-parse", "HEAD")
	stuck()
	if _, err := svc.Unpause(ctx); err == nil || !strings.Contains(err.Error(), "pause.json is as it was, and nothing was committed") {
		t.Errorf("an unpause whose commit fails: %v", err)
	}
	freed()
	if got, err := os.ReadFile(svc.Store.PausePath()); err != nil || string(got) != string(written) {
		t.Errorf("the pause after a failed unpause: %q, %v", got, err)
	}
	if got := testutil.GitOut(t, svc.Store.Dir, "rev-parse", "HEAD"); got != head {
		t.Fatal("the failed unpause moved the records")
	}
	if status := testutil.GitOut(t, svc.Store.Dir, "status", "--porcelain"); status != "" {
		t.Errorf("the records after a failed unpause:\n%s", status)
	}
	if was, err := svc.Unpause(ctx); err != nil || !samePause(was, pause) {
		t.Errorf("the unpause once git commits again: %+v, %v", was, err)
	}
}

// No session can set or lift the project's pause. A commit of the Architect's
// clone that adds, changes, or deletes pause.json is refused by the take as
// any path outside tickets/, runs/, and conflicts/ is: the records do not
// move, and the pause is as the Chief left it.
func TestTheTakeRefusesACommitThatTouchesThePause(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	good := `{"schema_version": 1, "by": "architect", "machine": "host-a", "at": "2026-10-08T12:00:00Z", "reason": "from the session"}` + "\n"
	cases := []struct {
		name   string
		paused bool // the Chief paused the project before the clone was made
		plant  func(t *testing.T, clone string)
		want   string
	}{
		{"adds", false, func(t *testing.T, clone string) {
			commitInClone(t, clone, map[string]string{PauseFile: good}, "a pause from the session")
		}, "adds pause.json, which is not a record under tickets/, runs/, or conflicts/"},
		{"changes", true, func(t *testing.T, clone string) {
			commitInClone(t, clone, map[string]string{PauseFile: good}, "the pause rewritten by the session")
		}, "changes pause.json, which is not a record under tickets/, runs/, or conflicts/"},
		{"deletes", true, func(t *testing.T, clone string) {
			testutil.Git(t, clone, "rm", "-q", PauseFile)
			testutil.Git(t, clone, "commit", "-q", "-m", "the pause lifted by the session")
		}, "deletes pause.json, which is not a record under tickets/, runs/, or conflicts/"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			remote := testutil.BareRemote(t)
			var warnMayor, warnDaemon, warnSession []string
			mayor := heldService(t, remote, "host-b", &warnMayor)
			refresh(t, mayor)
			mustCreate(t, mayor, Ticket{Title: "seed"})
			var pause *ProjectPause
			if c.paused {
				var err error
				if pause, err = mayor.Pause(context.Background(), "the Chief's own"); err != nil {
					t.Fatal(err)
				}
			}
			daemon := heldService(t, remote, "host-a", &warnDaemon)
			refresh(t, daemon)
			session := architectService(t, daemon, &warnSession)
			refresh(t, session)
			c.plant(t, session.Store.Dir)
			head := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD")

			_, err := daemon.TakeFrom(context.Background(), session.Store.Dir)
			var refused *TakeRefusedError
			if !errors.As(err, &refused) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want a refusal that says %q, got: %v", c.want, err)
			}
			if got := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD"); got != head {
				t.Errorf("the records moved to %s on a refused take", got)
			}
			got, err := daemon.Store.ReadPause()
			switch {
			case err != nil:
				t.Errorf("the pause after the take: %v", err)
			case c.paused && !samePause(got, pause):
				t.Errorf("the Chief's pause after the take: %+v", got)
			case !c.paused && got != nil:
				t.Errorf("the session's pause reached the records: %+v", got)
			}
		})
	}
}
