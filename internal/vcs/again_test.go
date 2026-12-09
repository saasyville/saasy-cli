//go:build integration

package vcs

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The files of the base commit a run may close in a session are its regular
// files. A link's path leads where the repo pointed it, so it is left out.
func TestFilesAtListsACommitsRegularFiles(t *testing.T) {
	f := newFixture(t)
	f.seedFiles(t, map[string]string{
		"regression/a_test.go":          "package regression\n",
		"regression/deep/[slug]/b.go":   "package slug\n",
		"regression/a name with spaces": "x\n",
		"tools/run.sh":                  "#!/bin/sh\n",
	})
	if err := os.Chmod(filepath.Join(f.seed, "tools", "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a_test.go", filepath.Join(f.seed, "regression", "link_test.go")); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, f.seed, "add", "-A")
	testutil.Git(t, f.seed, "commit", "-q", "-m", "a program and a link")
	testutil.Git(t, f.seed, "push", "-q", "origin", "main")
	base, err := f.repo.Base(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.FilesAt(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"README.md", "regression/a name with spaces", "regression/a_test.go", "regression/deep/[slug]/b.go", "tools/run.sh"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("FilesAt = %q, want %q", got, want)
	}
	if _, err := f.repo.FilesAt(t.Context(), "main"); err == nil {
		t.Error("a name that is not a commit ID must be refused")
	}
}

// A run that judges a verified commit again builds its Collected from a
// record, and nothing of the record is taken at its word.
func TestRecollectReturnsOnlyWhatCollectVerified(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	write(t, filepath.Join(f.repo.Clone, "one.txt"), "one\n")
	testutil.Git(t, f.repo.Clone, "add", "-A")
	testutil.Git(t, f.repo.Clone, "commit", "-q", "-m", "one", "-m", trailer(fixtureTicket))
	write(t, filepath.Join(f.repo.Clone, "two.txt"), "two\n")
	collected := f.collect(t, br)

	// The clone is not read: what Collect verified is in the daemon checkout.
	if err := f.repo.RemoveClone(); err != nil {
		t.Fatal(err)
	}
	again, err := f.repo.Recollect(t.Context(), br, collected.Tip)
	if err != nil {
		t.Fatalf("Recollect: %v", err)
	}
	if !reflect.DeepEqual(again, collected) {
		t.Errorf("Recollect = %+v, want what Collect returned: %+v", again, collected)
	}
	if len(again.Commits) != 2 {
		t.Errorf("the branch's commits: %v", again.Commits)
	}

	base := br.Base
	for name, c := range map[string]struct {
		br   Branch
		tip  string
		want string
	}{
		"another commit than the verified one": {br, base, "Collect verified"},
		"a base the commit is not built on":    {Branch{Name: br.Name, Ticket: br.Ticket, Base: collected.Tip[:39] + flip(collected.Tip[39:])}, collected.Tip, "not built on"},
		"another builder's branch":             {Branch{Name: strings.Replace(br.Name, "/api/", "/web/", 1), Ticket: br.Ticket, Base: base}, collected.Tip, "is not a branch of builder"},
		"another ticket's branch":              {Branch{Name: br.Name, Ticket: otherTicket, Base: base}, collected.Tip, "is not a branch of builder"},
		"a branch Collect never verified":      {Branch{Name: "agent/api/" + otherTicket + "-other", Ticket: otherTicket, Base: base}, collected.Tip, "has not verified"},
		"a tip that is no commit ID":           {br, "HEAD", "is not a branch of builder"},
	} {
		if _, err := f.repo.Recollect(t.Context(), c.br, c.tip); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want a refusal holding %q, got %v", name, c.want, err)
		}
	}
	// A verified ref that was cleared, as the ticket's next run clears it.
	testutil.Git(t, f.repo.Checkout, "update-ref", "-d", "refs/saasy/verified/"+br.Name)
	if _, err := f.repo.Recollect(t.Context(), br, collected.Tip); err == nil {
		t.Error("a commit that is no longer held as verified must be refused")
	}
}

// What Recollect cannot tell: which commit of origin's base branch a session
// started from. Any commit of that branch the verified commit is built on
// passes as the base, and the branch's commits are then counted from there.
// So the base is the caller's to name from a record of its own making, never
// from one somebody else could have written (the run command keeps one in the
// run's directory).
func TestRecollectTakesTheBaseFromItsCaller(t *testing.T) {
	f := newFixture(t)
	f.advanceRemote(t, "later.txt")
	br := f.branch(t)
	write(t, filepath.Join(f.repo.Clone, "one.txt"), "one\n")
	collected := f.collect(t, br)
	older := rev(t, f.repo.Checkout, br.Base+"~1")

	again, err := f.repo.Recollect(t.Context(), Branch{Name: br.Name, Ticket: br.Ticket, Base: older}, collected.Tip)
	if err != nil {
		t.Fatalf("an older commit of main under the branch is a base git cannot refuse: %v", err)
	}
	if len(again.Commits) != len(collected.Commits)+1 {
		t.Errorf("from the older base the branch has %d commits, from its own %d", len(again.Commits), len(collected.Commits))
	}
	// A commit that is not on origin's base branch is refused whoever names it.
	if _, err := f.repo.Recollect(t.Context(), Branch{Name: br.Name, Ticket: br.Ticket, Base: collected.Tip}, collected.Tip); err == nil {
		t.Error("the Builder's own commit passed as the base")
	}
}

// flip changes the last digit of a commit ID, for an ID that names nothing.
func flip(digit string) string {
	if digit == "0" {
		return "1"
	}
	return "0"
}

func TestOriginBranchesNamesTheCommitEachTicketBranchIsAt(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	write(t, filepath.Join(f.repo.Clone, "one.txt"), "one\n")
	collected := f.collect(t, br)
	if at, err := f.repo.OriginBranches(t.Context(), fixtureTicket); err != nil || len(at) != 0 {
		t.Fatalf("before a push origin holds no branch of the ticket: %v, %v", at, err)
	}
	if err := f.repo.Push(t.Context(), collected); err != nil {
		t.Fatal(err)
	}
	// A branch of another ticket, and one that only looks like the ticket's.
	main := rev(t, f.seed, "HEAD")
	testutil.Git(t, f.seed, "push", "-q", "origin", main+":refs/heads/agent/api/"+otherTicket+"-other", main+":refs/heads/notes/"+fixtureTicket)
	at, err := f.repo.OriginBranches(t.Context(), fixtureTicket)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{br.Name: collected.Tip}; !reflect.DeepEqual(at, want) {
		t.Errorf("OriginBranches = %v, want %v", at, want)
	}
	if names, err := f.repo.OnOrigin(t.Context(), fixtureTicket); err != nil || !reflect.DeepEqual(names, []string{br.Name}) {
		t.Errorf("OnOrigin = %v, %v", names, err)
	}
	// Pushed again at the same commit, as a run that takes the commit up again
	// does: nothing changes and nothing is refused.
	if err := f.repo.Push(t.Context(), collected); err != nil {
		t.Errorf("a second push of the same verified commit: %v", err)
	}
}
