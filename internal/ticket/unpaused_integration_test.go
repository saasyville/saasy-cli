//go:build integration

package ticket

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The pause as a claim's write asks for it, on records that two machines share.

// The pause is asked last before an unattended claim is written, on the
// records as origin has them: one that another machine pushed before the
// claim's pull refuses it, and so does one that lands before the claim's push,
// the claim's commit then undone. Neither leaves anything of the run at origin
// or here, and the pause reads the same on both machines.
func TestAPauseFromAnotherMachineIsSeenByTheClaim(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	paused := errors.New("the project is paused")
	for _, late := range []bool{false, true} {
		remote := testutil.BareRemote(t)
		var warnHere, warnOther []string
		mayor := heldService(t, remote, "host-b", &warnOther)
		refresh(t, mayor)
		tk := mustCreate(t, mayor, Ticket{Title: "run me"})
		here := heldService(t, remote, "host-a", &warnHere)
		refresh(t, here)
		own := here.As(config.ActorSaasy, thisRun)
		own.Unattended = true
		asked := 0
		own.Unpaused = func() error {
			asked++
			if p, err := own.Store.ReadPause(); err != nil || p != nil {
				return errors.Join(paused, err)
			}
			return nil
		}
		pause := func() {
			if _, err := mayor.Pause(t.Context(), "away"); err != nil {
				t.Errorf("the other machine's pause: %v", err)
			}
		}
		want := 1
		if late {
			want = 2
			own.claimPush = func(ctx context.Context, commit, expect string) error {
				own.claimPush = nil
				pause()
				return here.Repo.PushCommitExpecting(ctx, commit, expect)
			}
		} else {
			pause()
		}
		_, err := own.Transition(t.Context(), tk.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(here, thisRun, tk))
		if !errors.Is(err, paused) || asked != want {
			t.Errorf("late %v: the claim: %v, the pause asked %d times, want %d", late, err, asked, want)
		}
		if got, err := here.Store.ReadTicket(tk.ID); err != nil || got.Status != StatusReady || got.Version != tk.Version {
			t.Errorf("late %v: the ticket: %+v, %v", late, got, err)
		}
		if _, err := os.Lstat(here.Store.RunPath(thisRun)); !os.IsNotExist(err) {
			t.Errorf("late %v: the run's record is there: %v", late, err)
		}
		if n := testutil.GitOut(t, here.Store.Dir, "rev-list", "--count", "--grep="+thisRun, "HEAD", "origin/main"); n != "0" {
			t.Errorf("late %v: %s commits of the refused run", late, n)
		}
		if status := testutil.GitOut(t, here.Store.Dir, "status", "--porcelain"); status != "" {
			t.Errorf("late %v: the tree after the refused claim:\n%s", late, status)
		}
	}
}
