//go:build integration

package ticket

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// A transition that cannot be committed is not half made: the ticket and the
// run's record are put back as they were, so the files never say "claimed"
// beside a message that says nothing was. The next transition, once git can
// commit again, goes through, and its one commit holds both files.
func TestATransitionThatCannotBeCommittedIsPutBack(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	var warnings []string
	svc := gitService(t, testutil.BareRemote(t), "m1", &warnings)
	refresh(t, svc)
	created := mustCreate(t, svc, Ticket{Title: "run me"})
	own := svc.As(config.ActorSaasy, transitionRun)
	rec := &RunRecord{RunID: transitionRun, Ticket: created.ID, BuilderPart: BuilderPart{Builder: created.To}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now()}
	records := svc.Store.Dir
	before, err := os.ReadFile(svc.Store.TicketPath(created.ID))
	if err != nil {
		t.Fatal(err)
	}

	// Another git process holds the index: what a killed commit leaves behind.
	lock := filepath.Join(records, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = own.Transition(t.Context(), created.ID, []string{StatusReady}, StatusClaimed, "", rec)
	if err == nil || !strings.Contains(err.Error(), "were put back as they were") {
		t.Fatalf("want the failed commit reported with the files put back, got %v", err)
	}
	after, err := os.ReadFile(svc.Store.TicketPath(created.ID))
	if err != nil || string(after) != string(before) {
		t.Errorf("the ticket file must be as it was before the transition (%v)", err)
	}
	if _, err := os.Stat(svc.Store.RunPath(transitionRun)); !os.IsNotExist(err) {
		t.Errorf("the run's record must not be left behind: %v", err)
	}
	if rec.Status != "" {
		t.Errorf("the record in hand keeps its status, got %q", rec.Status)
	}
	if e, err := svc.Index.Get("", created.ID); err != nil || e.Ticket.Status != StatusReady {
		t.Errorf("the index must not show a transition that was not committed: %+v, %v", e, err)
	}

	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the records repo has changes left from the failed transition:\n%s", status)
	}
	if _, err := own.Transition(t.Context(), created.ID, []string{StatusReady}, StatusClaimed, "", rec); err != nil {
		t.Fatalf("the transition once git can commit: %v", err)
	}
	paths := testutil.GitOut(t, records, "show", "--name-only", "--format=", "HEAD")
	if !strings.Contains(paths, "runs/"+transitionRun+".json") || !strings.Contains(paths, "tickets/"+created.ID+".json") {
		t.Errorf("one commit holds the ticket and the run's record, got:\n%s", paths)
	}
	if author := testutil.GitOut(t, records, "log", "-1", "--format=%an"); author != config.ActorSaasy {
		t.Errorf("the commit is saasy's, got %q", author)
	}
	if e, err := svc.Index.Get("", created.ID); err != nil || e.Ticket.Status != StatusClaimed {
		t.Errorf("the index after the commit: %+v, %v", e, err)
	}
}

// Git's own lock left behind: a records write that fails on git's own lock
// file, which a git process killed mid-commit leaves behind, names the file,
// says what left it, and how to mend it, a write of a command's and a run's
// transition alike. Once the file is removed the next write goes through.
func TestAWriteStuckOnGitsLockSaysHowToMendIt(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	var warnings []string
	svc := heldService(t, testutil.BareRemote(t), "host-a", &warnings)
	refresh(t, svc)
	created := mustCreate(t, svc, Ticket{Title: "stuck"})
	lock := filepath.Join(svc.Store.Dir, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	own := svc.As(config.ActorSaasy, transitionRun)
	rec := &RunRecord{RunID: transitionRun, Ticket: created.ID, BuilderPart: BuilderPart{Builder: created.To}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now()}
	for name, write := range map[string]func() error{
		"a comment": func() error { _, err := svc.Comment(t.Context(), created.ID, "while stuck"); return err },
		"a run's transition": func() error {
			_, err := own.Transition(t.Context(), created.ID, []string{StatusReady}, StatusClaimed, "", rec)
			return err
		},
	} {
		err := write()
		if err == nil {
			t.Errorf("%s with git's lock left behind went through", name)
			continue
		}
		for _, want := range []string{lock, "killed mid-commit", "when no git process runs in " + svc.Store.Dir + ", remove the file"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the error lacks %q: %v", name, want, err)
			}
		}
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Comment(t.Context(), created.ID, "mended"); err != nil {
		t.Errorf("a write once the file is gone: %v", err)
	}
}
