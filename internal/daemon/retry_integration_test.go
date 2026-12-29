//go:build integration

package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The gate-again retry, over a bare remote: a run the daemon started that
// failed at its pull request is judged by this machine's copy of its record
// (gate again). The ticket's retries are raised with its comment, in one
// commit, pushed where the Chief's machine sees it; the ticket stays failed;
// and at the next tick, with room and the Builder free, the daemon starts
// `run <ticket> --gate-again --unattended --json` for it.
func TestARunFailedAtItsPullRequestIsRetriedAsAGateAgain(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	ctx := context.Background()
	tb := d.file("b", "open its pull request", false, ticket.PriorityNormal)
	d.mode(tb.ID, "fail")
	d.start()
	d.await("the run to say its run ID", func() bool {
		cs := d.server.children.all()
		return len(cs) == 1 && cs[0].RunID() == failRunID
	})

	// What the run writes in this machine's records as it goes, and its
	// failure at the pull request, as the child would have written them.
	own := d.server.svc.As(config.ActorSaasy, failRunID)
	rec := &ticket.RunRecord{RunID: failRunID, Ticket: tb.ID, BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}}, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: d.clock.Now()}
	for _, step := range [][2]string{{ticket.StatusReady, ticket.StatusClaimed}, {ticket.StatusClaimed, ticket.StatusInProgress}, {ticket.StatusInProgress, ticket.StatusVerifying}} {
		if step[1] == ticket.StatusVerifying {
			rec.VerifiedCommit = strings.Repeat("c", 40)
		}
		if _, err := own.Transition(ctx, tb.ID, []string{step[0]}, step[1], "", rec); err != nil {
			t.Fatal(err)
		}
	}
	rec.Failure = &ticket.RunFailure{Stage: run.StagePR, Reason: "GitHub answered 502: Bad Gateway"}
	if _, err := own.Transition(ctx, tb.ID, []string{ticket.StatusVerifying}, ticket.StatusFailed, "Run "+failRunID+" failed at pull-request on host-a: GitHub answered 502: Bad Gateway", rec); err != nil {
		t.Fatal(err)
	}
	keepRecord(t, d.p, rec)
	// The gate-again says another run ID, and waits to be ended.
	d.mode(tb.ID, "claim")
	if err := os.Remove(filepath.Join(d.record, "args-"+tb.ID)); err != nil {
		t.Fatal(err)
	}
	d.end(tb.ID)
	d.await("the failure to be judged", func() bool { return d.server.children.Count() == 0 && len(d.server.owedTickets()) == 1 })

	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || got.Status != ticket.StatusFailed || got.Retries != 1 {
		t.Fatalf("the ticket after the judgement: %+v, %v\n%s", got, err, d.logged.String())
	}
	if c := got.Comments[len(got.Comments)-1]; c.Author != config.ActorSaasy || c.Run != failRunID || c.Text != "retry 1 of 2 after run "+failRunID+" failed at pull-request: GitHub answered 502: Bad Gateway (a gate-again is owed)" {
		t.Errorf("the retry's comment: %+v", c)
	}
	if last := testutil.GitOut(t, d.p.Records("p"), "log", "-1", "--format=%an|%s"); last != config.ActorSaasy+"|ticket "+tb.ID+": retry after run "+failRunID {
		t.Errorf("the records' last commit: %q", last)
	}
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if e, err := d.mayor.Get(tb.ID); err != nil || e.Ticket.Status != ticket.StatusFailed || e.Ticket.Retries != 1 {
		t.Errorf("the other machine sees the ticket as %+v, %v", e, err)
	}
	if d.started(tb.ID) {
		t.Fatal("the gate-again was started before a tick")
	}

	// The next tick: room under the cap, and the Builder free.
	d.tick()
	d.await("the gate-again to start", func() bool { return d.started(tb.ID) })
	args, _ := os.ReadFile(filepath.Join(d.record, "args-"+tb.ID))
	if want := "run\n" + tb.ID + "\n--gate-again\n--unattended\n--project\np\n--root\n" + d.p.Root + "\n--picked-for\nb\n--place-fd\n4\n--json\n--secrets-fd\n3\n"; string(args) != want {
		t.Errorf("the gate-again's arguments:\n%s\nwant:\n%s", args, want)
	}
	d.await("its run ID", func() bool {
		cs := d.server.children.all()
		return len(cs) == 1 && cs[0].GateAgain && cs[0].RunID() == fakeRunID
	})
	if owed := d.server.owedTickets(); len(owed) != 0 {
		t.Errorf("still owed after its start: %v", owed)
	}
	d.finish(tb.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// The retries' table's row for collect with a verified commit and no cause,
// over a bare remote as the test above has the pull request's row: a run the
// daemon started whose move to verifying was not written, and whose failure at
// collect was, is judged gate again by this machine's copy of its record. Its
// retries are raised with the gate-again owed, the ticket stays failed, and at
// the next tick the daemon starts
// `run <ticket> --gate-again --unattended --json` for it, which says its run
// ID once it has taken the ticket up.
func TestARunFailedAtCollectWithAVerifiedCommitIsRetriedAsAGateAgain(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	ctx := context.Background()
	tb := d.file("b", "verified and never judged", false, ticket.PriorityNormal)
	d.mode(tb.ID, "fail")
	d.start()
	d.await("the run to say its run ID", func() bool {
		cs := d.server.children.all()
		return len(cs) == 1 && cs[0].RunID() == failRunID
	})

	// What the run writes in this machine's records as it goes: its claim and
	// its move to in_progress; then collect verifies the commit, the move to
	// verifying is not written, and the failure at collect is, with no cause.
	own := d.server.svc.As(config.ActorSaasy, failRunID)
	rec := &ticket.RunRecord{RunID: failRunID, Ticket: tb.ID, BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}}, RunEntry: claude, Attempt: ticket.AttemptFirst, Unattended: true, StartedAt: d.clock.Now()}
	for _, step := range [][2]string{{ticket.StatusReady, ticket.StatusClaimed}, {ticket.StatusClaimed, ticket.StatusInProgress}} {
		if _, err := own.Transition(ctx, tb.ID, []string{step[0]}, step[1], "", rec); err != nil {
			t.Fatal(err)
		}
	}
	rec.VerifiedCommit = strings.Repeat("c", 40)
	reason := "the ticket could not be moved to verifying: the records are locked. Its commit cccccccccc is verified and kept"
	rec.Failure = &ticket.RunFailure{Stage: run.StageCollect, Reason: reason}
	if _, err := own.Transition(ctx, tb.ID, []string{ticket.StatusInProgress}, ticket.StatusFailed, "Run "+failRunID+" failed at collect on host-a: "+reason, rec); err != nil {
		t.Fatal(err)
	}
	keepRecord(t, d.p, rec)
	// The gate-again says another run ID, and waits to be ended.
	d.mode(tb.ID, "claim")
	if err := os.Remove(filepath.Join(d.record, "args-"+tb.ID)); err != nil {
		t.Fatal(err)
	}
	d.end(tb.ID)
	d.await("the failure to be judged", func() bool { return d.server.children.Count() == 0 && len(d.server.owedTickets()) == 1 })

	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || got.Status != ticket.StatusFailed || got.Retries != 1 {
		t.Fatalf("the ticket after the judgement: %+v, %v\n%s", got, err, d.logged.String())
	}
	if c := got.Comments[len(got.Comments)-1]; c.Author != config.ActorSaasy || c.Run != failRunID || c.Text != "retry 1 of 2 after run "+failRunID+" failed at collect: "+reason+" (a gate-again is owed)" {
		t.Errorf("the retry's comment: %+v", c)
	}
	if log := d.logged.String(); !strings.Contains(log, `stage=collect judged="gate again"`) {
		t.Errorf("the judgement was not said as gate again at collect:\n%s", log)
	}
	if d.started(tb.ID) {
		t.Fatal("the gate-again was started before a tick")
	}

	// The next tick: room under the cap, and the Builder free.
	d.tick()
	d.await("the gate-again to start", func() bool { return d.started(tb.ID) })
	args, _ := os.ReadFile(filepath.Join(d.record, "args-"+tb.ID))
	if want := "run\n" + tb.ID + "\n--gate-again\n--unattended\n--project\np\n--root\n" + d.p.Root + "\n--picked-for\nb\n--place-fd\n4\n--json\n--secrets-fd\n3\n"; string(args) != want {
		t.Errorf("the gate-again's arguments:\n%s\nwant:\n%s", args, want)
	}
	d.await("its claim's run ID", func() bool {
		cs := d.server.children.all()
		return len(cs) == 1 && cs[0].GateAgain && cs[0].RunID() == fakeRunID
	})
	if owed := d.server.owedTickets(); len(owed) != 0 {
		t.Errorf("still owed after its start: %v", owed)
	}
	d.finish(tb.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Again from the branch is one commit, pushed, here over a bare remote: a run
// the daemon started whose gate failed a check of its own, its branch pushed,
// is judged by this machine's copy of its record and its ticket moved from
// failed to ready with no retry counted and the comment naming the run and the
// reason, as saasy with the run, in one commit pushed where the Chief's
// machine sees it; a review round's goes back to changes_requested, where its
// claim took it from.
func TestAgainFromTheBranchIsOneCommitPushed(t *testing.T) {
	remote := recordsRemote(t)
	p, svc := recordsWithoutGit(t)
	svc.Repo = machineClone(t, remote, "host-a")
	svc.Store = ticket.Store{Dir: svc.Repo.Dir}
	if err := svc.Store.Ensure(); err != nil {
		t.Fatal(err)
	}
	s, _, logged := daemonOver(t, p, svc)
	for i, claimed := range []string{"", ticket.StatusChangesRequested} {
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "its gate failed it"})
		if err != nil {
			t.Fatal(err)
		}
		runID := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7eb%d", i)
		failAt(t, p, svc, tk, runID, run.StageGate, true, checkFailed, func(r *ticket.RunRecord) {
			r.Pushed, r.Failure.Reason = true, "the gate failed test"
			if claimed != "" {
				r.Round, r.ContinuedCommit, r.ClaimedFrom = 2, strings.Repeat("a", 40), claimed
			}
		})
		rec, err := run.Kept(p, runID)
		if err != nil {
			t.Fatal(err)
		}
		before := testutil.GitOut(t, svc.Repo.Dir, "rev-parse", "HEAD")
		s.retry(tk.ID, tk.To, runID, rec)
		want := ticket.StatusReady
		if claimed != "" {
			want = claimed
		}
		got, err := svc.Store.ReadTicket(tk.ID)
		if err != nil || got.Status != want || got.Retries != 0 {
			t.Fatalf("claimed from %q: %+v, %v\n%s", claimed, got, err, logged.String())
		}
		if n := testutil.GitOut(t, svc.Repo.Dir, "rev-list", "--count", before+"..HEAD"); n != "1" {
			t.Errorf("claimed from %q, again from the branch wrote %s commits, want one", claimed, n)
		}
		if c := got.Comments[len(got.Comments)-1]; c.Author != config.ActorSaasy || c.Run != runID || c.Text != "again from the branch after run "+runID+" failed at gate: the gate failed test" {
			t.Errorf("claimed from %q, the comment: %+v", claimed, c)
		}
		if last := testutil.GitOut(t, svc.Repo.Dir, "log", "-1", "--format=%an|%s"); last != config.ActorSaasy+"|ticket "+tk.ID+": again from the branch after run "+runID {
			t.Errorf("claimed from %q, the records' last commit: %q", claimed, last)
		}
		if at := testutil.GitOut(t, svc.Repo.Dir, "ls-remote", remote, "refs/heads/main"); !strings.HasPrefix(at, testutil.GitOut(t, svc.Repo.Dir, "rev-parse", "HEAD")) {
			t.Errorf("claimed from %q, the write is not at origin: %q", claimed, at)
		}
	}
}

// The gate rows of the retries' table, over a bare remote: a run whose gate
// failed it on a check only the Chief can mend, beside one of the work's,
// waits: the daemon's comment naming the Chief's check and both ways on is one
// commit, pushed, and the ticket moves nothing, no retry counted and no
// gate-again owed. One whose gate the machine failed is gated again on
// retries: its retry is one commit, pushed, the ticket stays failed, and the
// gate-again is owed.
func TestTheChiefsGateFailureWaitsAndTheMachinesIsGatedAgain(t *testing.T) {
	remote := recordsRemote(t)
	p, svc := recordsWithoutGit(t)
	svc.Repo = machineClone(t, remote, "host-a")
	svc.Store = ticket.Store{Dir: svc.Repo.Dir}
	if err := svc.Store.Ensure(); err != nil {
		t.Fatal(err)
	}
	s, _, logged := daemonOver(t, p, svc)
	for i, c := range []struct {
		mend, comment string
		retries       int
		owed          bool
	}{
		{ticket.MendChief, "no retry after run %s failed at gate: the gate failed the branch's commit cccccccccc on a check only the Chief can mend (the failed checks that are the Chief's to mend: `diff-size`)", 0, false},
		{ticket.MendMachine, "retry 1 of 2 after run %s failed at gate: the gate failed (a gate-again is owed)", 1, true},
	} {
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "its gate failed it on a check of the " + c.mend + "'s"})
		if err != nil {
			t.Fatal(err)
		}
		runID := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7ef%d", i)
		failAt(t, p, svc, tk, runID, run.StageGate, true, func(r *ticket.RunRecord) {
			r.Pushed, r.Failure.Reason = true, "the gate failed"
			r.Gate = []ticket.GateResult{{Check: "lint", Mend: ticket.MendWork}, {Check: "diff-size", Mend: c.mend}}
		})
		rec, err := run.Kept(p, runID)
		if err != nil {
			t.Fatal(err)
		}
		before := testutil.GitOut(t, svc.Repo.Dir, "rev-parse", "HEAD")
		s.retry(tk.ID, tk.To, runID, rec)
		got, err := svc.Store.ReadTicket(tk.ID)
		if err != nil || got.Status != ticket.StatusFailed || got.Retries != c.retries || slices.Contains(s.owedTickets(), tk.ID) != c.owed {
			t.Fatalf("%s: %+v, %v, owed %v\n%s", c.mend, got, err, s.owedTickets(), logged.String())
		}
		if last := got.Comments[len(got.Comments)-1]; last.Author != config.ActorSaasy || last.Run != runID || !strings.HasPrefix(last.Text, fmt.Sprintf(c.comment, runID)) {
			t.Errorf("%s, the comment: %q", c.mend, last.Text)
		}
		if n := testutil.GitOut(t, svc.Repo.Dir, "rev-list", "--count", before+"..HEAD"); n != "1" {
			t.Errorf("%s: %s commits written, want one", c.mend, n)
		}
		if at := testutil.GitOut(t, svc.Repo.Dir, "ls-remote", remote, "refs/heads/main"); !strings.HasPrefix(at, testutil.GitOut(t, svc.Repo.Dir, "rev-parse", "HEAD")) {
			t.Errorf("%s, the write is not at origin: %q", c.mend, at)
		}
	}
}

// The daemon's word on a retry whose commit failed says what became of it.
// A commit git refused with the records where they were is put back, and
// the retry was not written; one whose outcome git could not say, HEAD
// unreadable, is left as the retry wrote it, and the retry may have been
// written.
func TestARetryWhoseCommitFailedIsSaidForWhatBecameOfIt(t *testing.T) {
	remote := recordsRemote(t)
	p, svc := recordsWithoutGit(t)
	svc.Repo = machineClone(t, remote, "host-a")
	svc.Store = ticket.Store{Dir: svc.Repo.Dir}
	if err := svc.Store.Ensure(); err != nil {
		t.Fatal(err)
	}
	s, _, logged := daemonOver(t, p, svc)
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "tried again"})
	if err != nil {
		t.Fatal(err)
	}
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e50"
	failAt(t, p, svc, tk, runID, run.StageLaunch, false)
	rec, err := run.Kept(p, runID)
	if err != nil {
		t.Fatal(err)
	}
	git := filepath.Join(svc.Repo.Dir, ".git")
	path := svc.Store.TicketPath(tk.ID)
	failed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// Another git process holds the index: the commit is refused, and HEAD
	// has not moved.
	if err := os.WriteFile(filepath.Join(git, "index.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s.retry(tk.ID, tk.To, runID, rec)
	if err := os.Remove(filepath.Join(git, "index.lock")); err != nil {
		t.Fatal(err)
	}
	if log := logged.String(); !strings.Contains(log, "the retry was not written: its write failed and was put back") || strings.Contains(log, "may have been written") {
		t.Errorf("the retry put back:\n%s", log)
	}
	if now, err := os.ReadFile(path); err != nil || string(now) != string(failed) {
		t.Fatalf("the retry put back left the ticket's file written: %v", err)
	}

	// HEAD cannot be read, before the commit or after it.
	head, err := os.ReadFile(filepath.Join(git, "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(git, "HEAD"), []byte("not a ref\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.retry(tk.ID, tk.To, runID, rec)
	if err := os.WriteFile(filepath.Join(git, "HEAD"), head, 0o644); err != nil {
		t.Fatal(err)
	}
	if log := logged.String(); !strings.Contains(log, "the retry may have been written: its commit failed, and whether it was made could not be found out") || strings.Count(log, "the retry was not written") != 1 {
		t.Errorf("the retry whose commit is unknown:\n%s", log)
	}
	if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Errorf("the ticket's file is not as the retry wrote it: %+v, %v", got, err)
	}
}
